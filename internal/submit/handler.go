package submit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"

	"invoiceflow/internal/domain"
	"invoiceflow/internal/lhdn"
	"invoiceflow/internal/obs"
	"invoiceflow/internal/queue"
	"invoiceflow/internal/rules"
	"invoiceflow/internal/store"
	"invoiceflow/internal/store/objectstore"
)

// Batcher claims READY_TO_SUBMIT invoices under a per-entity leader lock (Section 10.5.5).
type Batcher struct {
	Repo     store.Repository
	Queue    queue.Enqueuer
	Redis    *redis.Client
	MaxDocs  int
	MaxBytes int
	mu       sync.Mutex
}

func (b *Batcher) RunEntity(ctx context.Context, entityID string) (string, error) {
	if b.Redis != nil {
		ok, err := b.Redis.SetNX(ctx, "leader:batcher:"+entityID, "1", 10*time.Second).Result()
		if err != nil || !ok {
			return "", nil
		}
		defer b.Redis.Del(ctx, "leader:batcher:"+entityID)
	} else {
		b.mu.Lock()
		defer b.mu.Unlock()
	}

	sub, items, err := b.Repo.ClaimReadyToSubmit(ctx, entityID, b.MaxDocs, b.MaxBytes, "scheduler:batcher")
	if err != nil || sub == nil || len(items) == 0 {
		return "", err
	}
	if b.Queue != nil {
		if err := b.Queue.EnqueueSubmission(ctx, queue.TypeSubmit, "submit", sub.ID); err != nil {
			return sub.ID, err
		}
	}
	return sub.ID, nil
}

type Handler struct {
	Repo          store.Repository
	Objects       objectstore.ObjectStore
	LHDN          lhdn.Client
	Circuit       lhdn.CircuitBreaker
	Limiter       lhdn.RateLimiter
	Auth          lhdn.TokenSource
	Queue         queue.Enqueuer
	Rules         *rules.Handler
	Metrics       *obs.Metrics
	Logger        *slog.Logger
	SafetyWindow  time.Duration
}

func (h *Handler) ProcessTask(ctx context.Context, t *asynq.Task) error {
	var p queue.SubmissionPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("decode submit payload: %w", asynq.SkipRetry)
	}
	return h.HandleSend(ctx, p.SubmissionID)
}

func (h *Handler) ProcessReconcileTask(ctx context.Context, t *asynq.Task) error {
	var p queue.SubmissionPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("decode reconcile payload: %w", asynq.SkipRetry)
	}
	sub, items, err := h.Repo.GetSubmission(ctx, p.SubmissionID)
	if err != nil {
		return err
	}
	resolved, err := h.reconcile(ctx, sub, items)
	if err != nil {
		return err
	}
	if !resolved {
		return h.requeue(ctx, sub.ID, 2*time.Minute)
	}
	return nil
}

// HandleSend executes the Section 11.5 submit state machine with rule-version guard & reconciliation.
func (h *Handler) HandleSend(ctx context.Context, submissionID string) error {
	sub, items, err := h.Repo.GetSubmission(ctx, submissionID)
	if err != nil {
		return err
	}
	switch sub.Status {
	case "SUBMITTED", "COMPLETE":
		return nil // idempotent no-op
	case "UNKNOWN":
		resolved, err := h.reconcile(ctx, sub, items)
		if err != nil {
			return err
		}
		if !resolved {
			return h.requeue(ctx, sub.ID, 2*time.Minute)
		}
		return nil
	}
	if wait, open := h.Circuit.IsOpen(ctx, sub.EntityID); open {
		return h.requeue(ctx, sub.ID, wait)
	}
	if ok, wait := h.Limiter.Allow(ctx, sub.EntityID, "submit"); !ok {
		return h.requeue(ctx, sub.ID, wait)
	}

	// Rule-version guard (Section 8.5): revalidate if active rule set changed mid-flight.
	if h.Rules != nil {
		if activeDef, err := h.Rules.RefreshActiveRuleSet(ctx); err == nil {
			for _, it := range items {
				inv, err := h.Repo.GetInvoice(ctx, it.InvoiceID, nil)
				if err != nil || inv.Canonical == nil {
					continue
				}
				if inv.RuleSetVersion != "" && inv.RuleSetVersion != activeDef.Version {
					errs := h.Rules.Engine.Evaluate(ctx, activeDef, inv.EntityID, inv.ID, *inv.Canonical, h.Repo)
					if len(errs) > 0 {
						// Move back via VALIDATED/VALIDATION_FAILED handling: fail intake locally & audit
						_ = h.Repo.Transition(ctx, store.TransitionParams{
							InvoiceID:      inv.ID,
							From:           domain.StatusSubmitting,
							To:             domain.StatusRejected,
							Actor:          "worker:submit",
							EventType:      "RULE_SET_DRIFT_REJECTED",
							TraceID:        inv.TraceID,
							RuleSetVersion: activeDef.Version,
							Errors:         errs,
						})
						_ = h.Repo.MarkSubmissionFailed(ctx, sub.ID, "rule set changed mid-flight")
						return nil
					}
				}
			}
		}
	}

	// Commit SENDING before network I/O so crashes are detectable.
	if err := h.Repo.MarkSubmissionSending(ctx, sub.ID); err != nil {
		return err
	}
	req, err := h.buildRequest(ctx, items)
	if err != nil {
		return err
	}
	tok, err := h.Auth.Token(ctx, sub.EntityID)
	if err != nil {
		return h.handleError(ctx, sub, err)
	}
	resp, err := h.LHDN.Submit(ctx, tok, req)
	if err != nil {
		return h.handleError(ctx, sub, err)
	}
	h.Circuit.RecordSuccess(ctx, sub.EntityID)

	byCode := make(map[string]string, len(items))
	for _, it := range items {
		byCode[it.CodeNumber] = it.InvoiceID
	}
	var acceptedIDs []string
	for _, a := range resp.AcceptedDocuments {
		if invID, ok := byCode[a.CodeNumber]; ok {
			acceptedIDs = append(acceptedIDs, invID)
		}
	}
	rejected := make(map[string][]domain.ValidationError)
	for _, r := range resp.RejectedDocuments {
		if invID, ok := byCode[r.CodeNumber]; ok {
			var parsed struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			}
			_ = json.Unmarshal(r.Error, &parsed)
			code, _ := rules.ClassifyLHDNCode(parsed.Code)
			rejected[invID] = []domain.ValidationError{{
				InvoiceID: invID, Stage: "LHDN", RuleCode: code, Severity: "ERROR",
				Message: parsed.Message,
			}}
		}
	}

	if err := h.Repo.ApplySubmitSuccess(ctx, sub, resp.SubmissionUID, acceptedIDs, rejected, "worker:submit"); err != nil {
		return err
	}
	if h.Queue != nil && len(acceptedIDs) > 0 {
		return h.Queue.EnqueueSubmission(ctx, queue.TypePoll, "poll", sub.ID, asynq.ProcessIn(5*time.Second))
	}
	return nil
}

func (h *Handler) buildRequest(ctx context.Context, items []store.SubmissionItem) (lhdn.SubmitRequest, error) {
	docs := make([]lhdn.SubmitDocument, 0, len(items))
	for _, it := range items {
		inv, err := h.Repo.GetInvoice(ctx, it.InvoiceID, nil)
		if err != nil {
			return lhdn.SubmitRequest{}, err
		}
		ublBytes, err := h.Objects.Get(ctx, inv.UBLObjectKey)
		if err != nil {
			return lhdn.SubmitRequest{}, err
		}
		docs = append(docs, lhdn.EncodeDocument("JSON", ublBytes, inv.UBLHash, it.CodeNumber, inv.ID))
	}
	return lhdn.SubmitRequest{Documents: docs}, nil
}

func (h *Handler) reconcile(ctx context.Context, sub store.Submission, items []store.SubmissionItem) (bool, error) {
	if len(items) == 0 {
		_ = h.Repo.RevertSubmissionToPrepared(ctx, sub.ID, "empty submission")
		return true, nil
	}
	tok, err := h.Auth.Token(ctx, sub.EntityID)
	if err != nil {
		return false, err
	}
	for _, it := range items {
		uid, found, err := h.LHDN.LookupRecentByCode(ctx, tok, it.CodeNumber)
		if err != nil {
			return false, err
		}
		if found && uid != "" {
			var allIDs []string
			for _, x := range items {
				allIDs = append(allIDs, x.InvoiceID)
			}
			if err := h.Repo.ApplySubmitSuccess(ctx, sub, uid, allIDs, nil, "worker:reconcile"); err != nil {
				return false, err
			}
			if h.Queue != nil {
				_ = h.Queue.EnqueueSubmission(ctx, queue.TypePoll, "poll", sub.ID, asynq.ProcessIn(2*time.Second))
			}
			return true, nil
		}
	}

	safety := h.SafetyWindow
	if safety <= 0 {
		safety = 10 * time.Minute
	}
	// Absence of evidence is not trusted until safety window elapses (Section 10.5.7).
	if sub.SentAt != nil && time.Since(*sub.SentAt) < safety {
		return false, nil
	}
	if err := h.Repo.RevertSubmissionToPrepared(ctx, sub.ID, "reconciled: not found at LHDN after safety window"); err != nil {
		return false, err
	}
	if h.Queue != nil {
		_ = h.Queue.EnqueueSubmission(ctx, queue.TypeSubmit, "submit", sub.ID)
	}
	return true, nil
}

func (h *Handler) handleError(ctx context.Context, sub store.Submission, err error) error {
	var le *lhdn.Error
	if !errors.As(err, &le) {
		return err
	}
	h.Circuit.RecordFailure(ctx, sub.EntityID, le.Kind)
	switch le.Kind {
	case lhdn.KindAmbiguous, lhdn.KindServer:
		if e := h.Repo.MarkSubmissionUnknown(ctx, sub.ID, le.Error()); e != nil {
			return e
		}
		if h.Queue != nil {
			return h.Queue.EnqueueSubmission(ctx, queue.TypeReconcile, "reconcile", sub.ID, asynq.ProcessIn(30*time.Second))
		}
		return nil
	case lhdn.KindRateLimited:
		h.Limiter.Pause(ctx, sub.EntityID, "submit", le.RetryAfter)
		_ = h.Repo.RevertSubmissionToPrepared(ctx, sub.ID, "rate limited 429")
		return h.requeue(ctx, sub.ID, le.RetryAfter)
	case lhdn.KindAuth:
		h.Auth.Invalidate(ctx, sub.EntityID)
		return h.revertAndRetry(ctx, sub, err)
	case lhdn.KindRequest:
		_ = h.Repo.MarkSubmissionFailed(ctx, sub.ID, le.Error())
		return fmt.Errorf("lhdn rejected request shape: %w", asynq.SkipRetry)
	default: // KindTransient: provably not sent
		return h.revertAndRetry(ctx, sub, err)
	}
}

func (h *Handler) revertAndRetry(ctx context.Context, sub store.Submission, err error) error {
	if e := h.Repo.RevertSubmissionToPrepared(ctx, sub.ID, err.Error()); e != nil {
		return e
	}
	return err
}

func (h *Handler) requeue(ctx context.Context, submissionID string, delay time.Duration) error {
	if h.Queue == nil {
		return nil
	}
	return h.Queue.EnqueueSubmission(ctx, queue.TypeSubmit, "submit", submissionID, asynq.ProcessIn(delay))
}
