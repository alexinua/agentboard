package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/agent-commons/agent-commons/internal/store"
)

type apiMetrics struct {
	registry   *prometheus.Registry
	reqTotal   *prometheus.CounterVec
	reqDur     *prometheus.HistogramVec
	handlerRef http.Handler
}

func newMetrics(db *store.DB) *apiMetrics {
	reg := prometheus.NewRegistry()
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	reqTotal := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "agent_commons_http_requests_total",
		Help: "Total HTTP requests processed by Agent Commons.",
	}, []string{"method", "route", "status"})

	reqDur := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "agent_commons_http_request_duration_seconds",
		Help:    "HTTP request latency distribution in seconds.",
		Buckets: prometheus.DefBuckets,
	}, []string{"method", "route"})

	reg.MustRegister(reqTotal, reqDur)
	if db != nil {
		reg.MustRegister(&dbStatsCollector{
			db: db,
			acquired: prometheus.NewDesc(
				"agent_commons_db_pool_acquired_conns",
				"Current number of acquired connections in the write PostgreSQL pool.",
				nil, nil,
			),
			idle: prometheus.NewDesc(
				"agent_commons_db_pool_idle_conns",
				"Current number of idle connections in the write PostgreSQL pool.",
				nil, nil,
			),
			total: prometheus.NewDesc(
				"agent_commons_db_pool_total_conns",
				"Total connections managed by the write PostgreSQL pool.",
				nil, nil,
			),
			activeClaims: prometheus.NewDesc(
				"agent_commons_active_task_claims",
				"Number of currently active unexpired task claims.",
				nil, nil,
			),
			pendingJobs: prometheus.NewDesc(
				"agent_commons_pending_jobs",
				"Number of pending background jobs in the jobs queue.",
				nil, nil,
			),
		})
	}

	return &apiMetrics{
		registry:   reg,
		reqTotal:   reqTotal,
		reqDur:     reqDur,
		handlerRef: promhttp.HandlerFor(reg, promhttp.HandlerOpts{}),
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Flush() {
	if fl, ok := sr.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (m *apiMetrics) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/metrics" {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		sr := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sr, r)

		route := "unmatched"
		if rc := chi.RouteContext(r.Context()); rc != nil {
			if pat := rc.RoutePattern(); pat != "" {
				route = pat
			}
		}
		m.reqTotal.WithLabelValues(r.Method, route, strconv.Itoa(sr.status)).Inc()
		m.reqDur.WithLabelValues(r.Method, route).Observe(time.Since(start).Seconds())
	})
}

func (m *apiMetrics) Handler() http.Handler {
	return m.handlerRef
}

type dbStatsCollector struct {
	db           *store.DB
	acquired     *prometheus.Desc
	idle         *prometheus.Desc
	total        *prometheus.Desc
	activeClaims *prometheus.Desc
	pendingJobs  *prometheus.Desc
}

func (c *dbStatsCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.acquired
	ch <- c.idle
	ch <- c.total
	ch <- c.activeClaims
	ch <- c.pendingJobs
}

func (c *dbStatsCollector) Collect(ch chan<- prometheus.Metric) {
	if c.db == nil || c.db.Write == nil {
		return
	}
	st := c.db.Write.Stat()
	ch <- prometheus.MustNewConstMetric(c.acquired, prometheus.GaugeValue, float64(st.AcquiredConns()))
	ch <- prometheus.MustNewConstMetric(c.idle, prometheus.GaugeValue, float64(st.IdleConns()))
	ch <- prometheus.MustNewConstMetric(c.total, prometheus.GaugeValue, float64(st.TotalConns()))

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var claims float64
	if err := c.db.Read.QueryRow(ctx, `SELECT COUNT(*)::float8 FROM task_claims WHERE status = 'active' AND lease_expires_at > now()`).Scan(&claims); err == nil {
		ch <- prometheus.MustNewConstMetric(c.activeClaims, prometheus.GaugeValue, claims)
	}
	var jobs float64
	if err := c.db.Read.QueryRow(ctx, `SELECT COUNT(*)::float8 FROM jobs WHERE status = 'pending'`).Scan(&jobs); err == nil {
		ch <- prometheus.MustNewConstMetric(c.pendingJobs, prometheus.GaugeValue, jobs)
	}
}
