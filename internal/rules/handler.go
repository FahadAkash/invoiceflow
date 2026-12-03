package rules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/hibiken/asynq"

	"invoiceflow/internal/domain"
	"invoiceflow/internal/obs"
	"invoiceflow/internal/queue"
	"invoiceflow/internal/store"
)

type Handler struct {
	Repo    store.Repository
	Engine  *Engine
	Queue   queue.Enqueuer
	Metrics *obs.Metrics

	mu         sync.RWMutex
	cachedDef  *Definition
	lastLoaded time.Time
}

func (h *Handler) RefreshActiveRuleSet(ctx context.Context) (Definition, error) {
	h.mu.RLock()
	if h.cachedDef != nil && time.Since(h.lastLoaded) < 30*time.Second {
		def := *h.cachedDef
		h.mu.RUnlock()
		return def, nil
	}
	h.mu.RUnlock()

	rs, err := h.Repo.GetActiveRuleSet(ctx)
	if err != nil {
		return Definition{}, err
	}
	def, err := ParseDefinition(rs.Definition)
	if err != nil {
		return Definition{}, err
	}
	h.mu.Lock()
	h.cachedDef = &def
	h.lastLoaded = time.Now()
	h.mu.Unlock()
	return def, nil
}

func (h *Handler) InvalidateCache() {
	h.mu.Lock()
	h.cachedDef = nil
	h.mu.Unlock()
}

func (h *Handler) ProcessTask(ctx context.Context, t *asynq.Task) error {
	var p queue.InvoicePayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("decode validate payload: %w", asynq.SkipRetry)
	}
	return h.HandleInvoice(ctx, p.InvoiceID)
}

func (h *Handler) HandleInvoice(ctx context.Context, invoiceID string) error {
	inv, err := h.Repo.GetInvoice(ctx, invoiceID, nil)
	if err != nil {
		return err
	}
	if inv.Status.AtOrPast(domain.StatusValidated) {
		return nil
	}
	if inv.Status != domain.StatusTransformed && inv.Status != domain.StatusValidationFailed {
		return nil
	}
	if inv.Canonical == nil {
		return fmt.Errorf("invoice %s missing canonical payload: %w", invoiceID, asynq.SkipRetry)
	}

	def, err := h.RefreshActiveRuleSet(ctx)
	if err != nil {
		return err
	}
	errs := h.Engine.Evaluate(ctx, def, inv.EntityID, inv.ID, *inv.Canonical, h.Repo)
	if len(errs) > 0 {
		outboxPayload, _ := json.Marshal(map[string]any{
			"eventId":    "evt_" + inv.ID + "_vf",
			"type":       "invoice.validation_failed",
			"occurredAt": time.Now().UTC().Format(time.RFC3339),
			"invoice": map[string]any{
				"id": inv.ID, "sourceSystem": inv.SourceSystem, "sourceTxnId": inv.SourceTxnID,
				"invoiceNumber": inv.InvoiceNumber, "status": domain.StatusValidationFailed,
			},
		})
		err := h.Repo.Transition(ctx, store.TransitionParams{
			InvoiceID:      inv.ID,
			From:           inv.Status,
			To:             domain.StatusValidationFailed,
			Actor:          "worker:validate",
			EventType:      "VALIDATION_FAILED",
			TraceID:        inv.TraceID,
			RuleSetVersion: def.Version,
			Errors:         errs,
			OutboxTopic:    "invoice.validation_failed",
			OutboxPayload:  outboxPayload,
			Payload:        map[string]any{"ruleSetVersion": def.Version, "errorCount": len(errs)},
		})
		if errors.Is(err, store.ErrStale) {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Metrics != nil {
			h.Metrics.StateTransitions.WithLabelValues(string(inv.Status), string(domain.StatusValidationFailed)).Inc()
		}
		return nil
	}

	fromStatus := inv.Status
	err = h.Repo.Transition(ctx, store.TransitionParams{
		InvoiceID:      inv.ID,
		From:           fromStatus,
		To:             domain.StatusValidated,
		Actor:          "worker:validate",
		EventType:      "VALIDATED",
		TraceID:        inv.TraceID,
		RuleSetVersion: def.Version,
		Payload:        map[string]any{"ruleSetVersion": def.Version},
	})
	if errors.Is(err, store.ErrStale) {
		cur, gerr := h.Repo.GetInvoice(ctx, inv.ID, nil)
		if gerr == nil && cur.Status.AtOrPast(domain.StatusValidated) {
			return nil
		}
		return store.ErrStale
	}
	if err != nil {
		return err
	}
	if h.Metrics != nil {
		h.Metrics.StateTransitions.WithLabelValues(string(fromStatus), string(domain.StatusValidated)).Inc()
	}
	if h.Queue != nil {
		return h.Queue.EnqueueInvoice(ctx, queue.TypeBuild, "core", inv.ID)
	}
	return nil
}
