package transform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/hibiken/asynq"

	"invoiceflow/internal/domain"
	"invoiceflow/internal/obs"
	"invoiceflow/internal/queue"
	"invoiceflow/internal/store"
	"invoiceflow/internal/store/objectstore"
)

type Handler struct {
	Repo    store.Repository
	Objects objectstore.ObjectStore
	Mapper  *Mapper
	Queue   queue.Enqueuer
	Metrics *obs.Metrics
}

func (h *Handler) ProcessTask(ctx context.Context, t *asynq.Task) error {
	var p queue.InvoicePayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("decode transform payload: %w", asynq.SkipRetry)
	}
	return h.HandleInvoice(ctx, p.InvoiceID)
}

func (h *Handler) HandleInvoice(ctx context.Context, invoiceID string) error {
	inv, err := h.Repo.GetInvoice(ctx, invoiceID, nil)
	if err != nil {
		return err
	}
	if inv.Status.AtOrPast(domain.StatusTransformed) {
		return nil
	}
	if inv.Status != domain.StatusReceived {
		return nil
	}

	ent, err := h.Repo.GetEntity(ctx, inv.EntityID)
	if err != nil {
		return err
	}
	raw, err := h.Objects.Get(ctx, inv.RawObjectKey)
	if err != nil {
		return err
	}

	batchRef := inv.BatchID
	canon, errs := h.Mapper.Map(raw, ent.TIN, ent.LegalName, inv.SourceSystem, inv.SourceTxnID, batchRef, inv.DocumentType)
	if len(errs) > 0 {
		err := h.Repo.Transition(ctx, store.TransitionParams{
			InvoiceID:      inv.ID,
			From:           domain.StatusReceived,
			To:             domain.StatusTransformFailed,
			Actor:          "worker:transform",
			EventType:      "TRANSFORM_FAILED",
			TraceID:        inv.TraceID,
			MappingVersion: h.Mapper.Version(),
			Errors:         errs,
			Payload:        map[string]any{"errorCount": len(errs)},
		})
		if errors.Is(err, store.ErrStale) {
			return h.recheckStale(ctx, inv.ID, domain.StatusTransformFailed)
		}
		return err
	}

	err = h.Repo.Transition(ctx, store.TransitionParams{
		InvoiceID:      inv.ID,
		From:           domain.StatusReceived,
		To:             domain.StatusTransformed,
		Actor:          "worker:transform",
		EventType:      "TRANSFORMED",
		TraceID:        inv.TraceID,
		Canonical:      &canon,
		MappingVersion: h.Mapper.Version(),
		Payload:        map[string]any{"mappingVersion": h.Mapper.Version()},
	})
	if errors.Is(err, store.ErrStale) {
		return h.recheckStale(ctx, inv.ID, domain.StatusTransformed)
	}
	if err != nil {
		return err
	}
	if h.Metrics != nil {
		h.Metrics.StateTransitions.WithLabelValues(string(domain.StatusReceived), string(domain.StatusTransformed)).Inc()
	}
	if h.Queue != nil {
		return h.Queue.EnqueueInvoice(ctx, queue.TypeValidate, "core", inv.ID)
	}
	return nil
}

func (h *Handler) recheckStale(ctx context.Context, invoiceID string, target domain.Status) error {
	inv, err := h.Repo.GetInvoice(ctx, invoiceID, nil)
	if err != nil {
		return err
	}
	if inv.Status.AtOrPast(target) || inv.Status == target {
		return nil
	}
	return store.ErrStale
}
