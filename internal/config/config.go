package config

import (
	"os"
	"strconv"
	"strings"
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
