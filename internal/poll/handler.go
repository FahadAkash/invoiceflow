package poll

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/hibiken/asynq"

	"invoiceflow/internal/domain"
	"invoiceflow/internal/lhdn"
	"invoiceflow/internal/obs"
	"invoiceflow/internal/queue"
	"invoiceflow/internal/rules"
	"invoiceflow/internal/store"
)

type Handler struct {
	Repo         store.Repository
	LHDN         lhdn.Client
	Auth         lhdn.TokenSource
	Queue        queue.Enqueuer
	Metrics      *obs.Metrics
	Logger       *slog.Logger
	AIEnabled    bool
	InitialDelay time.Duration
	PollCap      time.Duration
	MaxAge       time.Duration
}

func (h *Handler) ProcessTask(ctx context.Context, t *asynq.Task) error {
	var p queue.SubmissionPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("decode poll payload: %w", asynq.SkipRetry)
	}
	return h.HandlePoll(ctx, p.SubmissionID, 1)
}

func (h *Handler) HandlePoll(ctx context.Context, submissionID string, attempt int) error {
	sub, items, err := h.Repo.GetSubmission(ctx, submissionID)
	if err != nil {
		return err
	}
	if sub.Status == "COMPLETE" || sub.LHDNSubmissionUID == "" {
		return nil
	}
	maxAge := h.MaxAge
	if maxAge <= 0 {
		maxAge = 24 * time.Hour
	}
	if time.Since(sub.PreparedAt) > maxAge && h.Logger != nil {
		h.Logger.Warn("submission non-terminal beyond max age", "submission_id", sub.ID, "age", time.Since(sub.PreparedAt).String())
	}

	tok, err := h.Auth.Token(ctx, sub.EntityID)
	if err != nil {
		return err
	}
	statusResp, err := h.LHDN.GetSubmission(ctx, tok, sub.LHDNSubmissionUID)
	if err != nil {
		return err
	}

	byCode := make(map[string]string, len(items))
	for _, it := range items {
		byCode[it.CodeNumber] = it.InvoiceID
	}

	var updates []store.PollItemUpdate
	var acceptedInvoices []string
	var rejectedInvoices []string

	for _, ds := range statusResp.DocumentSummary {
		invID, ok := byCode[ds.CodeNumber]
		if !ok {
			continue
		}
		switch ds.Status {
		case "Valid":
			updates = append(updates, store.PollItemUpdate{
				InvoiceID:        invID,
				Accepted:         true,
				LHDNDocumentUUID: ds.UUID,
				LHDNLongID:       ds.LongID,
			})
			acceptedInvoices = append(acceptedInvoices, invID)
		case "Invalid":
			rawErrs, _ := json.Marshal(ds.ValidationErrors)
			var ves []domain.ValidationError
			for _, e := range ds.ValidationErrors {
				mappedCode, isUnknown := rules.ClassifyLHDNCode(e.Code)
				if isUnknown && h.Logger != nil {
					h.Logger.Warn("LHDN_UNKNOWN spec-change alert", "submission_id", sub.ID, "invoice_id", invID, "raw_code", e.Code)
				}
				ves = append(ves, domain.ValidationError{
					InvoiceID: invID,
					Stage:     "LHDN",
					RuleCode:  mappedCode,
					Severity:  "ERROR",
					FieldPath: e.Target,
					Actual:    e.Code,
					Message:   e.Message,
				})
			}
			updates = append(updates, store.PollItemUpdate{
				InvoiceID:     invID,
				Accepted:      false,
				Errors:        ves,
				RawLHDNErrors: rawErrs,
			})
			rejectedInvoices = append(rejectedInvoices, invID)
		}
	}

	allTerminal := false
	if len(updates) > 0 {
		allTerminal, err = h.Repo.ApplyPollResults(ctx, sub, updates, "worker:poll")
		if err != nil {
			return err
		}
		if h.Metrics != nil {
			for range acceptedInvoices {
				h.Metrics.StateTransitions.WithLabelValues(string(domain.StatusSubmitted), string(domain.StatusAccepted)).Inc()
			}
			for range rejectedInvoices {
				h.Metrics.StateTransitions.WithLabelValues(string(domain.StatusSubmitted), string(domain.StatusRejected)).Inc()
			}
		}
	}

	if h.Queue != nil {
		for _, id := range acceptedInvoices {
			_ = h.Queue.EnqueueInvoice(ctx, queue.TypePDF, "pdf", id)
			_ = h.Queue.EnqueueInvoice(ctx, queue.TypeNotify, "notify", id)
		}
		for _, id := range rejectedInvoices {
			_ = h.Queue.EnqueueInvoice(ctx, queue.TypeNotify, "notify", id)
			if h.AIEnabled {
				_ = h.Queue.EnqueueInvoice(ctx, queue.TypeInvestigate, "ai", id)
			}
		}
	}

	if !allTerminal && statusResp.OverallStatus == "InProgress" && h.Queue != nil {
		delay := h.backoff(attempt)
		return h.Queue.EnqueueSubmission(ctx, queue.TypePoll, "poll", sub.ID, asynq.ProcessIn(delay))
	}
	return nil
}

// backoff computes 5s, 10s, 20s... capped at PollCap (2m default).
func (h *Handler) backoff(attempt int) time.Duration {
	base := h.InitialDelay
	if base <= 0 {
		base = 5 * time.Second
	}
	capDur := h.PollCap
	if capDur <= 0 {
		capDur = 2 * time.Minute
	}
	d := base << uint(max(0, attempt-1))
	if d > capDur || d <= 0 {
		return capDur
	}
	return d
}
