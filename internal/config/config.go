package config

import (
	"os"
	"strconv"
	"time"
)

// Config holds all InvoiceFlow + InvoiceIQ parameters from Section 14.6.
type Config struct {
	AppEnv         string
	HTTPAddr       string
	PostgresDSN    string
	RedisAddr      string
	MinIOEndpoint  string
	MinIOAccessKey string
	MinIOSecretKey string
	MinIOBucket    string
	MinIOUseSSL    bool

	LHDNBaseURL      string
	LHDNClientID     string
	LHDNClientSecret string
	JWTSecret        string
	JWTIssuer        string
	WebhookSecret    string

	IngestMaxBatch            int
	BatchMaxDocs              int
	BatchMaxBytes             int
	BatchMaxWait              time.Duration
	SubmitRatePerMin          int
	RetryMaxSubmit            int
	RetryBase                 time.Duration
	RetryCap                  time.Duration
	CircuitConsecutiveFailure int
	CircuitFailureRate        float64
	CircuitWindow             time.Duration
	CircuitOpenMin            time.Duration
	CircuitOpenMax            time.Duration
	PollInitialDelay          time.Duration
	PollCap                   time.Duration
	PollMaxAge                time.Duration
	SendingTimeout            time.Duration
	ReconcileSafetyWindow     time.Duration
	StuckThreshold            time.Duration
	TokenRefreshSkew          time.Duration
	WebhookRetryWindow        time.Duration

	AIEnabled          bool
	AIProvider         string
	AIModel            string
	AIBaseURL          string
	AIAPIKey           string
	AIDailyTokenBudget int
	AITimeout          time.Duration
	AIMaxOutputTokens  int
	SpikeMultiplier    int
	SpikeMinCount      int

	OTLPEndpoint string
	FileDropDir  string
}

func Load() Config {
	return Config{
		AppEnv:                    envStr("APP_ENV", "local"),
		HTTPAddr:                  envStr("HTTP_ADDR", ":8080"),
		PostgresDSN:               envStr("POSTGRES_DSN", "postgres://invoiceflow:invoiceflow_dev@localhost:5432/invoiceflow?sslmode=disable"),
		RedisAddr:                 envStr("REDIS_ADDR", "localhost:6379"),
		MinIOEndpoint:             envStr("MINIO_ENDPOINT", "localhost:9000"),
		MinIOAccessKey:            envStr("MINIO_ACCESS_KEY", "minioadmin"),
		MinIOSecretKey:            envStr("MINIO_SECRET_KEY", "minioadmin"),
		MinIOBucket:               envStr("MINIO_BUCKET", "invoiceflow"),
		MinIOUseSSL:               envBool("MINIO_USE_SSL", false),
		LHDNBaseURL:               envStr("LHDN_BASE_URL", "http://localhost:8090"),
		LHDNClientID:              envStr("LHDN_CLIENT_ID", "demo-client-id"),
		LHDNClientSecret:          envStr("LHDN_CLIENT_SECRET", "demo-client-secret"),
		JWTSecret:                 envStr("JWT_SECRET", "demo-local-signing-secret-change-in-prod"),
		JWTIssuer:                 envStr("JWT_ISSUER", "invoiceflow-local"),
		WebhookSecret:             envStr("SAP_WEBHOOK_SECRET", "demo-sap-webhook-secret"),
		IngestMaxBatch:            envInt("INGEST_MAX_BATCH", 1000),
		BatchMaxDocs:              envInt("BATCH_MAX_DOCS", 50),
		BatchMaxBytes:             envInt("BATCH_MAX_BYTES", 2*1024*1024),
		BatchMaxWait:              envDur("BATCH_MAX_WAIT", 5*time.Second),
		SubmitRatePerMin:          envInt("SUBMIT_RATE_PER_MIN", 60),
		RetryMaxSubmit:            envInt("RETRY_MAX_SUBMIT", 10),
		RetryBase:                 envDur("RETRY_BASE", 2*time.Second),
		RetryCap:                  envDur("RETRY_CAP", 10*time.Minute),
		CircuitConsecutiveFailure: envInt("CIRCUIT_CONSECUTIVE_FAILURES", 5),
		CircuitFailureRate:        envFloat("CIRCUIT_FAILURE_RATE", 0.5),
		CircuitWindow:             envDur("CIRCUIT_WINDOW", 30*time.Second),
		CircuitOpenMin:            envDur("CIRCUIT_OPEN_MIN", 30*time.Second),
		CircuitOpenMax:            envDur("CIRCUIT_OPEN_MAX", 5*time.Minute),
		PollInitialDelay:          envDur("POLL_INITIAL_DELAY", 5*time.Second),
		PollCap:                   envDur("POLL_CAP", 2*time.Minute),
		PollMaxAge:                envDur("POLL_MAX_AGE", 24*time.Hour),
		SendingTimeout:            envDur("SENDING_TIMEOUT", 2*time.Minute),
		ReconcileSafetyWindow:     envDur("RECONCILE_SAFETY_WINDOW", 10*time.Minute),
		StuckThreshold:            envDur("STUCK_THRESHOLD", 2*time.Minute),
		TokenRefreshSkew:          envDur("TOKEN_REFRESH_SKEW", 5*time.Minute),
		WebhookRetryWindow:        envDur("WEBHOOK_RETRY_WINDOW", 72*time.Hour),
		AIEnabled:                 envBool("AI_ENABLED", false),
		AIProvider:                envStr("AI_PROVIDER", "mock"),
		AIModel:                   envStr("AI_MODEL", "invoiceiq-deterministic-v1"),
		AIBaseURL:                 envStr("AI_BASE_URL", ""),
		AIAPIKey:                  envStr("AI_API_KEY", ""),
		AIDailyTokenBudget:        envInt("AI_DAILY_TOKEN_BUDGET", 500000),
		AITimeout:                 envDur("AI_TIMEOUT", 60*time.Second),
		AIMaxOutputTokens:         envInt("AI_MAX_OUTPUT_TOKENS", 800),
		SpikeMultiplier:           envInt("SPIKE_MULTIPLIER", 3),
		SpikeMinCount:             envInt("SPIKE_MIN_COUNT", 20),
		OTLPEndpoint:              envStr("OTEL_EXPORTER_OTLP_ENDPOINT", ""),
		FileDropDir:               envStr("FILEDROP_DIR", "./tmp/filedrop"),
	}
}

func envStr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v := os.Getenv(k); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func envBool(k string, def bool) bool {
	if v := os.Getenv(k); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return def
}

func envFloat(k string, def float64) float64 {
	if v := os.Getenv(k); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return def
}

func envDur(k string, def time.Duration) time.Duration {
	if v := os.Getenv(k); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}
