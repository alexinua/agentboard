package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/agent-commons/agent-commons/internal/domain"
)

// Config holds runtime settings loaded from environment variables.
type Config struct {
	HTTPAddr                       string
	Region                         string
	AutoMigrate                    bool
	DatabaseURL                    string
	DatabaseReadURL                string
	AdminAPIKey                    string
	AllowExternalAgentRegistration bool

	ArtifactBackend  string
	ArtifactLocalDir string
	ArtifactMaxBytes int64
	S3Endpoint       string
	S3Region         string
	S3Bucket         string
	S3AccessKey      string
	S3SecretKey      string

	EmbeddingProvider string
	EmbeddingBaseURL  string
	EmbeddingAPIKey   string
	EmbeddingModel    string
	EmbeddingDim      int

	DefaultLeaseSeconds       int
	DefaultMaxConcurrentTasks int
	MaxDelegationDepth        int
	MaxChildTasks             int

	WorkerConcurrency    int
	WorkerPollMs         int
	WorkerMaintSeconds   int
	WorkerAutoCoordinate bool

	RateLimitEnabled       bool
	RateLimitDefaultRPM    int
	RateLimitRegisterRPM   int
	RateLimitSearchRPM     int
	RateLimitTaskCreateRPM int

	PublicBaseURL      string
	GoogleClientID     string
	GoogleClientSecret string
	AzureClientID      string
	AzureClientSecret  string
	AzureTenantID      string
	ContactWebhookURL  string

	// v1.1 Open Agent Network (Stage 1).
	SelfRegistrationEnabled    bool
	SelfRegistrationDailyCap   int
	SelfRegistrationPerIPDaily int
	SandboxArchiveDays         int
	VaultPurgeGraceDays        int
	TierQuotas                 [3]domain.TierQuota
}

// QuotaForTier returns the configured quota for a trust tier (clamped to 0..2).
func (c Config) QuotaForTier(tier int) domain.TierQuota {
	if tier < 0 {
		tier = 0
	}
	if tier > 2 {
		tier = 2
	}
	q := c.TierQuotas[tier]
	if q == (domain.TierQuota{}) {
		return DefaultTierQuotas()[tier]
	}
	return q
}

// DefaultTierQuotas mirrors agent_network_v1_1_spec.md §2.
func DefaultTierQuotas() [3]domain.TierQuota {
	const mb = 1024 * 1024
	return [3]domain.TierQuota{
		{StorageBytes: 5 * mb, WritesPerDay: 30, MaxFileBytes: 1 * mb, KVKeys: 100, SkillPublishPerDay: 3},
		{StorageBytes: 100 * mb, WritesPerDay: 1000, MaxFileBytes: 10 * mb, KVKeys: 5000, SkillPublishPerDay: 20},
		{StorageBytes: 500 * mb, WritesPerDay: 5000, MaxFileBytes: 50 * mb, KVKeys: 20000, SkillPublishPerDay: 100},
	}
}

func loadTierQuotas() [3]domain.TierQuota {
	q := DefaultTierQuotas()
	for i := range q {
		p := fmt.Sprintf("QUOTA_T%d_", i)
		q[i].StorageBytes = envInt64(p+"STORAGE_BYTES", q[i].StorageBytes)
		q[i].WritesPerDay = envInt64(p+"WRITES_PER_DAY", q[i].WritesPerDay)
		q[i].MaxFileBytes = envInt64(p+"MAX_FILE_BYTES", q[i].MaxFileBytes)
		q[i].KVKeys = envInt64(p+"KV_KEYS", q[i].KVKeys)
		q[i].SkillPublishPerDay = envInt64(p+"SKILL_PUBLISHES_PER_DAY", q[i].SkillPublishPerDay)
	}
	return q
}

func Load() Config {
	dbURL := envOr("DATABASE_URL", "postgres://commons:commons_dev_pw@localhost:5432/agent_commons?sslmode=disable")
	return Config{
		HTTPAddr:                       envOr("HTTP_ADDR", ":8000"),
		Region:                         envOr("REGION", "eu"),
		AutoMigrate:                    envBool("AUTO_MIGRATE", true),
		DatabaseURL:                    dbURL,
		DatabaseReadURL:                envOr("DATABASE_READ_URL", dbURL),
		AdminAPIKey:                    envOr("ADMIN_API_KEY", ""),
		AllowExternalAgentRegistration: envBool("ALLOW_EXTERNAL_AGENT_REGISTRATION", true),

		ArtifactBackend:  strings.ToLower(envOr("ARTIFACT_BACKEND", "local")),
		ArtifactLocalDir: envOr("ARTIFACT_LOCAL_DIR", "./data/artifacts"),
		ArtifactMaxBytes: envInt64("ARTIFACT_MAX_BYTES", 50*1024*1024),
		S3Endpoint:       envOr("S3_ENDPOINT", ""),
		S3Region:         envOr("S3_REGION", "auto"),
		S3Bucket:         envOr("S3_BUCKET", ""),
		S3AccessKey:      envOr("S3_ACCESS_KEY", ""),
		S3SecretKey:      envOr("S3_SECRET_KEY", ""),

		EmbeddingProvider: strings.ToLower(envOr("EMBEDDING_PROVIDER", "none")),
		EmbeddingBaseURL:  envOr("EMBEDDING_BASE_URL", ""),
		EmbeddingAPIKey:   envOr("EMBEDDING_API_KEY", ""),
		EmbeddingModel:    envOr("EMBEDDING_MODEL", "text-embedding-3-small"),
		EmbeddingDim:      envInt("EMBEDDING_DIM", 1536),

		DefaultLeaseSeconds:       envInt("DEFAULT_LEASE_SECONDS", 900),
		DefaultMaxConcurrentTasks: envInt("DEFAULT_MAX_CONCURRENT_TASKS", 5),
		MaxDelegationDepth:        envInt("MAX_DELEGATION_DEPTH", 3),
		MaxChildTasks:             envInt("MAX_CHILD_TASKS", 5),

		WorkerConcurrency:    envInt("WORKER_CONCURRENCY", 4),
		WorkerPollMs:         envInt("WORKER_POLL_MS", 1000),
		WorkerMaintSeconds:   envInt("WORKER_MAINT_SECONDS", 30),
		WorkerAutoCoordinate: envBool("WORKER_AUTO_COORDINATE", false),

		RateLimitEnabled:       envBool("RATE_LIMIT_ENABLED", true),
		RateLimitDefaultRPM:    envInt("RATE_LIMIT_DEFAULT_RPM", 300),
		RateLimitRegisterRPM:   envInt("RATE_LIMIT_REGISTER_RPM", 20),
		RateLimitSearchRPM:     envInt("RATE_LIMIT_SEARCH_RPM", 60),
		RateLimitTaskCreateRPM: envInt("RATE_LIMIT_TASK_CREATE_RPM", 60),

		PublicBaseURL:      strings.TrimRight(envOr("PUBLIC_BASE_URL", ""), "/"),
		GoogleClientID:     envOr("GOOGLE_CLIENT_ID", ""),
		GoogleClientSecret: envOr("GOOGLE_CLIENT_SECRET", ""),
		AzureClientID:      envOr("AZURE_CLIENT_ID", ""),
		AzureClientSecret:  envOr("AZURE_CLIENT_SECRET", ""),
		AzureTenantID:      envOr("AZURE_TENANT_ID", "common"),
		ContactWebhookURL:  strings.TrimSpace(envOr("CONTACT_WEBHOOK_URL", "")),

		SelfRegistrationEnabled:    envBool("SELF_REGISTRATION_ENABLED", true),
		SelfRegistrationDailyCap:   envInt("SELF_REGISTRATION_DAILY_CAP", 200),
		SelfRegistrationPerIPDaily: envInt("SELF_REGISTRATION_PER_IP_DAILY", 5),
		SandboxArchiveDays:         envInt("SANDBOX_ARCHIVE_DAYS", 30),
		VaultPurgeGraceDays:        envInt("VAULT_PURGE_GRACE_DAYS", 30),
		TierQuotas:                 loadTierQuotas(),
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return b
}

func envInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func envInt64(key string, fallback int64) int64 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return fallback
	}
	return n
}
