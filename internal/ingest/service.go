package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"invoiceflow/internal/domain"
	"invoiceflow/internal/obs"
	"invoiceflow/internal/queue"
	"invoiceflow/internal/store"
	"invoiceflow/internal/store/objectstore"
)

var (
	ErrIdempotencyMismatch = errors.New("idempotency key reused with different request body")
	ErrBatchTooLarge       = errors.New("batch exceeds maximum allowed records")
)

type BatchRecord struct {
	TxnID   string          `json:"txnId"`
	Payload json.RawMessage `json:"payload"`
}

type BatchRequest struct {
	EntityID     string              `json:"entityId"`
	SourceSystem string              `json:"sourceSystem"`
	BatchRef     string              `json:"batchRef"`
	DocumentType domain.DocumentType `json:"documentType"`
	Records      []BatchRecord       `json:"records"`
}

type RecordOutcome struct {
	TxnID     string `json:"txnId"`
	InvoiceID string `json:"invoiceId"`
	Outcome   string `json:"outcome"` // CREATED, DUPLICATE, CONFLICT
}

type BatchResponse struct {
	BatchID    string          `json:"batchId"`
	Accepted   int             `json:"accepted"`
	Duplicates int             `json:"duplicates"`
	Conflicts  int             `json:"conflicts"`
	Records    []RecordOutcome `json:"records"`
}

type Service struct {
	Repo     store.Repository
	Objects  objectstore.ObjectStore
	Queue    queue.Enqueuer
	Metrics  *obs.Metrics
	MaxBatch int
}

// IngestBatch validates, deduplicates, stores raw payloads, inserts RECEIVED invoices, and enqueues transform tasks.
func (s *Service) IngestBatch(ctx context.Context, idempotencyKey string, rawBody []byte, req BatchRequest) (int, BatchResponse, error) {
	if req.EntityID == "" || req.SourceSystem == "" || req.BatchRef == "" || len(req.Records) == 0 {
		return http.StatusBadRequest, BatchResponse{}, fmt.Errorf("entityId, sourceSystem, batchRef, and records are required")
	}
	if req.DocumentType == "" {
		req.DocumentType = domain.DocTypeInvoice
	}
	maxBatch := s.MaxBatch
	if maxBatch <= 0 {
		maxBatch = 1000
	}
	if len(req.Records) > maxBatch {
		return http.StatusRequestEntityTooLarge, BatchResponse{}, ErrBatchTooLarge
	}

	reqHash := sha256Hex(rawBody)
	if idempotencyKey != "" {
		existing, err := s.Repo.GetIdempotencyKey(ctx, req.EntityID, idempotencyKey)
		if err != nil {
			return http.StatusInternalServerError, BatchResponse{}, err
		}
		if existing != nil {
			if existing.RequestHash != reqHash {
				return http.StatusUnprocessableEntity, BatchResponse{}, ErrIdempotencyMismatch
			}
			var cached BatchResponse
			if err := json.Unmarshal(existing.ResponseBody, &cached); err == nil {
				return existing.StatusCode, cached, nil
			}
		}
	}

	batch, err := s.Repo.GetOrCreateBatch(ctx, req.EntityID, req.SourceSystem, req.BatchRef, len(req.Records))
	if err != nil {
		return http.StatusInternalServerError, BatchResponse{}, err
	}

	resp := BatchResponse{
		BatchID: batch.ID,
		Records: make([]RecordOutcome, 0, len(req.Records)),
	}

	for _, rec := range req.Records {
		if rec.TxnID == "" || len(rec.Payload) == 0 {
			continue
		}
		canonicalBytes := canonicalJSONBytes(rec.Payload)
		rawHash := sha256Hex(canonicalBytes)
		objKey := fmt.Sprintf("raw/%s/%s/%s.json", req.EntityID, req.BatchRef, rec.TxnID)
		if err := s.Objects.Put(ctx, objKey, canonicalBytes, "application/json"); err != nil {
			return http.StatusInternalServerError, BatchResponse{}, err
		}
		traceID := obs.NewTraceID()
		res, err := s.Repo.InsertInvoice(ctx, store.NewInvoice{
			EntityID:     req.EntityID,
			BatchID:      batch.ID,
			SourceSystem: req.SourceSystem,
			SourceTxnID:  rec.TxnID,
			DocumentType: req.DocumentType,
			Version:      1,
			RawObjectKey: objKey,
			RawHash:      rawHash,
			TraceID:      traceID,
		})
		if err != nil {
			return http.StatusInternalServerError, BatchResponse{}, err
		}

		outcome := "CREATED"
		switch {
		case res.Created:
			resp.Accepted++
			if s.Metrics != nil {
				s.Metrics.InvoicesIngested.WithLabelValues(req.EntityID, req.SourceSystem).Inc()
				s.Metrics.StateTransitions.WithLabelValues("NONE", string(domain.StatusReceived)).Inc()
			}
			// Enqueue failure leaves invoice safely in RECEIVED for reconciler recovery.
			if s.Queue != nil {
				_ = s.Queue.EnqueueInvoice(ctx, queue.TypeTransform, "core", res.ID)
			}
		case res.Conflict:
			outcome = "CONFLICT"
			resp.Conflicts++
			if s.Metrics != nil {
				s.Metrics.DuplicatesPrevented.WithLabelValues("conflict").Inc()
			}
		default:
			outcome = "DUPLICATE"
			resp.Duplicates++
			if s.Metrics != nil {
				s.Metrics.DuplicatesPrevented.WithLabelValues("exact").Inc()
			}
		}

		resp.Records = append(resp.Records, RecordOutcome{
			TxnID:     rec.TxnID,
			InvoiceID: res.ID,
			Outcome:   outcome,
		})
	}

	_ = s.Repo.UpdateBatchCounts(ctx, batch.ID, resp.Accepted, resp.Duplicates, resp.Conflicts)

	if idempotencyKey != "" {
		b, _ := json.Marshal(resp)
		_ = s.Repo.SaveIdempotencyKey(ctx, store.IdempotencyRecord{
			EntityID:     req.EntityID,
			Key:          idempotencyKey,
			RequestHash:  reqHash,
			StatusCode:   http.StatusAccepted,
			ResponseBody: b,
		})
	}
	return http.StatusAccepted, resp, nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func canonicalJSONBytes(raw json.RawMessage) []byte {
	var anyVal any
	if err := json.Unmarshal(raw, &anyVal); err != nil {
		return raw
	}
	out, err := json.Marshal(anyVal)
	if err != nil {
		return raw
	}
	return out
}
