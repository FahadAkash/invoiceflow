package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"invoiceflow/internal/audit"
	"invoiceflow/internal/domain"
)

var (
	ErrNotFound = errors.New("not found")
	ErrStale    = errors.New("invoice status changed by another actor")
)

type NewInvoice struct {
	EntityID     string
	BatchID      string
	SourceSystem string
	SourceTxnID  string
	DocumentType domain.DocumentType
	Version      int
	ParentID     string
	RawObjectKey string
	RawHash      string
	TraceID      string
}

type InsertResult struct {
	ID       string
	Created  bool
	Conflict bool
}

type Batch struct {
	ID             string    `json:"id"`
	EntityID       string    `json:"entityId"`
	SourceSystem   string    `json:"sourceSystem"`
	BatchRef       string    `json:"batchRef"`
	TotalCount     int       `json:"totalCount"`
	AcceptedCount  int       `json:"acceptedCount"`
	DuplicateCount int       `json:"duplicateCount"`
	ConflictCount  int       `json:"conflictCount"`
	CreatedAt      time.Time `json:"createdAt"`
}

type IdempotencyRecord struct {
	EntityID     string
	Key          string
	RequestHash  string
	StatusCode   int
	ResponseBody json.RawMessage
}

type Customer struct {
	ID         string `json:"id"`
	EntityID   string `json:"entityId"`
	ExternalID string `json:"externalId"`
	Name       string `json:"name"`
	TIN        string `json:"tin"`
	Email      string `json:"email"`
}

type Entity struct {
	ID        string `json:"id"`
	LegalName string `json:"legalName"`
	TIN       string `json:"tin"`
}

type Submission struct {
	ID                string     `json:"id"`
	EntityID          string     `json:"entityId"`
	Status            string     `json:"status"`
	DocCount          int        `json:"docCount"`
	RequestHash       string     `json:"requestHash"`
	LHDNSubmissionUID string     `json:"lhdnSubmissionUid,omitempty"`
	Attempts          int        `json:"attempts"`
	LastError         string     `json:"lastError,omitempty"`
	PreparedAt        time.Time  `json:"preparedAt"`
	SentAt            *time.Time `json:"sentAt,omitempty"`
	CompletedAt       *time.Time `json:"completedAt,omitempty"`
}

type SubmissionItem struct {
	SubmissionID     string          `json:"submissionId"`
	InvoiceID        string          `json:"invoiceId"`
	CodeNumber       string          `json:"codeNumber"`
	LHDNDocumentUUID string          `json:"lhdnDocumentUuid,omitempty"`
	IntakeStatus     string          `json:"intakeStatus,omitempty"`
	FinalStatus      string          `json:"finalStatus,omitempty"`
	Errors           json.RawMessage `json:"errors,omitempty"`
}

type OutboxEvent struct {
	ID            int64           `json:"id"`
	EntityID      string          `json:"entityId"`
	AggregateID   string          `json:"aggregateId"`
	Topic         string          `json:"topic"`
	Payload       json.RawMessage `json:"payload"`
	Status        string          `json:"status"`
	Attempts      int             `json:"attempts"`
	NextAttemptAt time.Time       `json:"nextAttemptAt"`
	LastError     string          `json:"lastError,omitempty"`
	CreatedAt     time.Time       `json:"createdAt"`
}

type WebhookEndpoint struct {
	ID        string `json:"id"`
	EntityID  string `json:"entityId"`
	URL       string `json:"url"`
	SecretRef string `json:"secretRef"`
	Active    bool   `json:"active"`
}

type RuleSet struct {
	Version       string          `json:"version"`
	Status        string          `json:"status"`
	EffectiveFrom string          `json:"effectiveFrom"`
	Definition    json.RawMessage `json:"definition"`
	CreatedBy     string          `json:"createdBy"`
	CreatedAt     time.Time       `json:"createdAt"`
}

type User struct {
	ID        string   `json:"id"`
	Email     string   `json:"email"`
	Role      string   `json:"role"`
	EntityIDs []string `json:"entityIds"`
	Active    bool     `json:"active"`
}

type AIInvestigation struct {
	ID                 string          `json:"id"`
	EntityID           string          `json:"entityId"`
	InvoiceID          string          `json:"invoiceId"`
	PatternID          string          `json:"patternId,omitempty"`
	Trigger            string          `json:"trigger"`
	Status             string          `json:"status"`
	Model              string          `json:"model"`
	PromptVersion      string          `json:"promptVersion"`
	InputHash          string          `json:"inputHash"`
	ContextSnapshotKey string          `json:"contextSnapshotKey,omitempty"`
	Output             json.RawMessage `json:"output,omitempty"`
	Verification       json.RawMessage `json:"verification,omitempty"`
	TokensIn           int             `json:"tokensIn"`
	TokensOut          int             `json:"tokensOut"`
	LatencyMs          int             `json:"latencyMs"`
	Feedback           string          `json:"feedback,omitempty"`
	FeedbackComment    string          `json:"feedbackComment,omitempty"`
	CreatedBy          string          `json:"createdBy"`
	CreatedAt          time.Time       `json:"createdAt"`
}

type AIPattern struct {
	ID              string          `json:"id"`
	EntityID        string          `json:"entityId"`
	PatternKey      string          `json:"patternKey"`
	Stage           string          `json:"stage"`
	RuleCode        string          `json:"ruleCode"`
	FieldPath       string          `json:"fieldPath,omitempty"`
	SourceSystem    string          `json:"sourceSystem,omitempty"`
	FirstSeen       time.Time       `json:"firstSeen"`
	LastSeen        time.Time       `json:"lastSeen"`
	OccurrenceCount int             `json:"occurrenceCount"`
	Status          string          `json:"status"`
	Explanation     json.RawMessage `json:"explanation,omitempty"`
}

type InvoiceFilter struct {
	EntityIDs      []string
	Status         string
	CustomerID     string
	InvoiceNumber  string
	LHDNUUID       string
	BatchID        string
	Cursor         string
	Limit          int
}

type TransitionParams struct {
	InvoiceID      string
	From           domain.Status
	To             domain.Status
	Actor          string
	EventType      string
	TraceID        string
	Reason         string
	Payload        map[string]any
	Canonical      *domain.CanonicalInvoice
	MappingVersion string
	RuleSetVersion string
	UBLObjectKey   string
	UBLHash        string
	Errors         []domain.ValidationError
	OutboxTopic    string
	OutboxPayload  json.RawMessage
}

type PollItemUpdate struct {
	InvoiceID        string
	Accepted         bool
	LHDNDocumentUUID string
	LHDNLongID       string
	Errors           []domain.ValidationError
	RawLHDNErrors    json.RawMessage
}

// Repository defines the unified storage contract backed by PostgreSQL or MemoryStore.
type Repository interface {
	GetEntity(ctx context.Context, entityID string) (Entity, error)
	ListActiveEntities(ctx context.Context) ([]Entity, error)

	GetIdempotencyKey(ctx context.Context, entityID, key string) (*IdempotencyRecord, error)
	SaveIdempotencyKey(ctx context.Context, rec IdempotencyRecord) error

	GetOrCreateBatch(ctx context.Context, entityID, sourceSystem, batchRef string, total int) (Batch, error)
	UpdateBatchCounts(ctx context.Context, batchID string, accepted, duplicates, conflicts int) error
	GetBatch(ctx context.Context, batchID string, entityIDs []string) (Batch, map[string]int, error)

	InsertInvoice(ctx context.Context, in NewInvoice) (InsertResult, error)
	CreateInvoiceVersion(ctx context.Context, rejectedID string, canonical domain.CanonicalInvoice, actor, reason, traceID string) (domain.Invoice, error)
	CreateCreditNote(ctx context.Context, origID string, canonical domain.CanonicalInvoice, actor, reason, traceID string) (domain.Invoice, error)
	GetInvoice(ctx context.Context, id string, entityIDs []string) (domain.Invoice, error)
	ListInvoices(ctx context.Context, f InvoiceFilter) ([]domain.Invoice, string, error)
	InvoiceStatusCounts(ctx context.Context, entityIDs []string) (map[string]int, error)
	InvoiceNumberExists(ctx context.Context, entityID string, docType domain.DocumentType, number, excludeInvoiceID string) (bool, error)

	GetCustomerByExternalID(ctx context.Context, entityID, externalID string) (*Customer, error)
	ListCustomerInvoices(ctx context.Context, entityID, customerExternalOrID string, entityIDs []string) ([]domain.Invoice, error)

	GetValidationErrors(ctx context.Context, invoiceID string) ([]domain.ValidationError, error)
	Transition(ctx context.Context, p TransitionParams) error
	UpdatePDFResult(ctx context.Context, invoiceID, pdfStatus, pdfObjectKey string) error
	UpdateNotifyStatus(ctx context.Context, invoiceID, notifyStatus string) error

	GetAuditTimeline(ctx context.Context, invoiceID string) ([]audit.Event, error)
	VerifyAuditScope(ctx context.Context, invoiceID string, entityIDs []string) (audit.VerificationResult, error)
	SaveAuditCheckpoint(ctx context.Context, entityID, day string, lastEventID int64, rootHash string) error

	ClaimReadyToSubmit(ctx context.Context, entityID string, maxDocs int, maxBytes int, actor string) (*Submission, []SubmissionItem, error)
	GetSubmission(ctx context.Context, id string) (Submission, []SubmissionItem, error)
	MarkSubmissionSending(ctx context.Context, id string) error
	MarkSubmissionUnknown(ctx context.Context, id, reason string) error
	MarkSubmissionFailed(ctx context.Context, id, reason string) error
	RevertSubmissionToPrepared(ctx context.Context, id, reason string) error
	ApplySubmitSuccess(ctx context.Context, sub Submission, lhdnUID string, acceptedIDs []string, rejected map[string][]domain.ValidationError, actor string) error
	ApplyPollResults(ctx context.Context, sub Submission, updates []PollItemUpdate, actor string) (allTerminal bool, err error)

	FetchDueOutbox(ctx context.Context, asOf time.Time, limit int) ([]OutboxEvent, error)
	MarkOutboxSent(ctx context.Context, id int64, invoiceID string) error
	RescheduleOutbox(ctx context.Context, id int64, invoiceID string, nextAttempt time.Time, lastErr string, dead bool) error
	ListWebhookEndpoints(ctx context.Context, entityID string) ([]WebhookEndpoint, error)
	SaveWebhookEndpoint(ctx context.Context, ep WebhookEndpoint) (WebhookEndpoint, error)

	GetActiveRuleSet(ctx context.Context) (*RuleSet, error)
	ListRuleSets(ctx context.Context) ([]RuleSet, error)
	SaveRuleSet(ctx context.Context, rs RuleSet) error
	ActivateRuleSet(ctx context.Context, version, actor, reason string) error

	ListUsers(ctx context.Context) ([]User, error)
	GetUserByEmail(ctx context.Context, email string) (*User, error)
	SaveUser(ctx context.Context, u User) (User, error)

	FindStuckInvoices(ctx context.Context, status domain.Status, olderThan time.Duration) ([]domain.Invoice, error)
	FindStaleSendingSubmissions(ctx context.Context, olderThan time.Duration) ([]Submission, error)
	FindPendingPDFInvoices(ctx context.Context, olderThan time.Duration) ([]domain.Invoice, error)

	SaveAIInvestigation(ctx context.Context, inv AIInvestigation) (AIInvestigation, error)
	GetAIInvestigation(ctx context.Context, id string, entityIDs []string) (AIInvestigation, error)
	GetAIInvestigationByHash(ctx context.Context, entityID, inputHash string) (*AIInvestigation, error)
	ListHelpfulByRule(ctx context.Context, entityID, ruleCode string, limit int) ([]AIInvestigation, error)
	SetAIFeedback(ctx context.Context, id, feedback, comment string) error
	ListSimilarFailures(ctx context.Context, entityID, ruleCode string, limit int) ([]domain.Invoice, int, error)
	UpsertAIPattern(ctx context.Context, p AIPattern) (AIPattern, error)
	ListAIPatterns(ctx context.Context, entityIDs []string) ([]AIPattern, error)
	UpdateAIPatternStatus(ctx context.Context, id, status string) error
}
