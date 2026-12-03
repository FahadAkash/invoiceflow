package obs

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Metrics registers all 19 metrics specified in Section 13.1.
type Metrics struct {
	InvoicesIngested      *prometheus.CounterVec
	DuplicatesPrevented   *prometheus.CounterVec
	StateTransitions      *prometheus.CounterVec
	InvoicesInStatus      *prometheus.GaugeVec
	StageDuration         *prometheus.HistogramVec
	EndToEndDuration      *prometheus.HistogramVec
	BacklogAgeSeconds     *prometheus.GaugeVec
	TaskDuration          *prometheus.HistogramVec
	QueueDepth            *prometheus.GaugeVec
	DeadLetterTotal       *prometheus.CounterVec
	LHDNRequests          *prometheus.CounterVec
	LHDNRequestSeconds    *prometheus.HistogramVec
	CircuitState          *prometheus.GaugeVec
	RateLimitWaits        *prometheus.CounterVec
	OutboxLagSeconds      prometheus.Gauge
	AuditVerifyFailures   prometheus.Counter
	AIInvestigations      *prometheus.CounterVec
	AIVerifierViolations  *prometheus.CounterVec
	AITokens              *prometheus.CounterVec
}

func NewMetrics(reg prometheus.Registerer) *Metrics {
	if reg == nil {
		reg = prometheus.DefaultRegisterer
	}
	f := promauto.With(reg)
	return &Metrics{
		InvoicesIngested: f.NewCounterVec(prometheus.CounterOpts{
			Name: "invoiceflow_invoices_ingested_total",
			Help: "Total ingested invoices by entity and source system.",
		}, []string{"entity", "source"}),
		DuplicatesPrevented: f.NewCounterVec(prometheus.CounterOpts{
			Name: "invoiceflow_duplicates_prevented_total",
			Help: "Total duplicate or conflicting ingestions prevented.",
		}, []string{"kind"}),
		StateTransitions: f.NewCounterVec(prometheus.CounterOpts{
			Name: "invoiceflow_state_transitions_total",
			Help: "Total invoice state transitions.",
		}, []string{"from", "to"}),
		InvoicesInStatus: f.NewGaugeVec(prometheus.GaugeOpts{
			Name: "invoiceflow_invoices_in_status",
			Help: "Current count of invoices in each pipeline status.",
		}, []string{"status"}),
		StageDuration: f.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "invoiceflow_stage_duration_seconds",
			Help:    "Duration spent per pipeline stage.",
			Buckets: prometheus.DefBuckets,
		}, []string{"stage"}),
		EndToEndDuration: f.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "invoiceflow_end_to_end_seconds",
			Help:    "End-to-end latency from received to accepted or rejected.",
			Buckets: prometheus.ExponentialBuckets(0.1, 2, 12),
		}, []string{"outcome"}),
		BacklogAgeSeconds: f.NewGaugeVec(prometheus.GaugeOpts{
			Name: "invoiceflow_backlog_age_seconds",
			Help: "Age in seconds of the oldest invoice per status.",
		}, []string{"status"}),
		TaskDuration: f.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "invoiceflow_task_duration_seconds",
			Help:    "Asynq background task execution duration.",
			Buckets: prometheus.DefBuckets,
		}, []string{"task_type", "result"}),
		QueueDepth: f.NewGaugeVec(prometheus.GaugeOpts{
			Name: "invoiceflow_queue_depth",
			Help: "Current queue depth by queue and state.",
		}, []string{"queue", "state"}),
		DeadLetterTotal: f.NewCounterVec(prometheus.CounterOpts{
			Name: "invoiceflow_dead_letter_total",
			Help: "Total tasks moved to dead-letter archive.",
		}, []string{"task_type"}),
		LHDNRequests: f.NewCounterVec(prometheus.CounterOpts{
			Name: "invoiceflow_lhdn_requests_total",
			Help: "Total calls to LHDN API by endpoint and status class.",
		}, []string{"endpoint", "status_class"}),
		LHDNRequestSeconds: f.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "invoiceflow_lhdn_request_seconds",
			Help:    "Latency of LHDN API calls.",
			Buckets: prometheus.DefBuckets,
		}, []string{"endpoint"}),
		CircuitState: f.NewGaugeVec(prometheus.GaugeOpts{
			Name: "invoiceflow_circuit_state",
			Help: "LHDN circuit breaker state per entity (0 closed, 1 half-open, 2 open).",
		}, []string{"entity"}),
		RateLimitWaits: f.NewCounterVec(prometheus.CounterOpts{
			Name: "invoiceflow_rate_limit_waits_total",
			Help: "Total rate limiter pauses per endpoint.",
		}, []string{"endpoint"}),
		OutboxLagSeconds: f.NewGauge(prometheus.GaugeOpts{
			Name: "invoiceflow_outbox_lag_seconds",
			Help: "Age in seconds of the oldest pending outbox row.",
		}),
		AuditVerifyFailures: f.NewCounter(prometheus.CounterOpts{
			Name: "invoiceflow_audit_verify_failures_total",
			Help: "Detected hash-chain tampering verification failures (must remain 0).",
		}),
		AIInvestigations: f.NewCounterVec(prometheus.CounterOpts{
			Name: "invoiceflow_ai_investigations_total",
			Help: "Total InvoiceIQ investigations by outcome status.",
		}, []string{"status"}),
		AIVerifierViolations: f.NewCounterVec(prometheus.CounterOpts{
			Name: "invoiceflow_ai_verifier_violations_total",
			Help: "Total InvoiceIQ deterministic verifier violations by kind.",
		}, []string{"kind"}),
		AITokens: f.NewCounterVec(prometheus.CounterOpts{
			Name: "invoiceflow_ai_tokens_total",
			Help: "Total LLM tokens consumed by direction (in, out).",
		}, []string{"direction"}),
	}
}
