---
name: invoiceflow-pipeline-invariants
description: >-
  Guides implementation and verification of InvoiceFlow's core pipeline invariants:
  the 11-state invoice state machine, state-guarded SQL updates, hash-chained audit_events,
  transactional outbox webhooks, and multi-layer idempotency. Use when editing domain statuses,
  PostgreSQL transitions, Asynq queue handlers, ingestion deduplication, or webhook delivery.
---

# InvoiceFlow Pipeline Invariants

Reference: `docs/PROJECT_SPECIFICATION.md` Sections 8.4, 9.3, 10.1–10.3, 10.5.1, 10.5.11, 11.5.

## 1. Exact Status State Machine (`internal/domain/status.go`)

Allowed statuses (11 total):
`RECEIVED`, `TRANSFORM_FAILED`, `TRANSFORMED`, `VALIDATION_FAILED`, `VALIDATED`,
`READY_TO_SUBMIT`, `SUBMITTING`, `SUBMITTED`, `ACCEPTED`, `REJECTED`, `CANCELLED`.

- Every transition MUST check `domain.CanTransition(from, to)`.
- Handlers receiving `postgres.ErrStale` MUST reload the invoice and return `nil` if `inv.Status.AtOrPast(target)`.
- A `REJECTED` invoice is terminal for that version; corrections create `version + 1` via `POST /invoices/{id}/versions` starting at `RECEIVED`.

## 2. Atomic State + Audit + Outbox (`internal/store/postgres/transition.go`)

1. Open DB transaction `tx`.
2. Execute `UPDATE invoices SET status = $3::invoice_status, row_version = row_version + 1, updated_at = now() WHERE id = $1 AND status = $2::invoice_status RETURNING entity_id`.
3. Call `audit.Append(ctx, tx, ...)` in the SAME `tx`:
   - `seq` increments per `invoice_id` (starting from `1`, `prev_hash = strings.Repeat("0", 64)`).
   - `now := time.Now().UTC().Truncate(time.Microsecond)` (matches PostgreSQL microsecond precision).
   - `hash = SHA-256(prev_hash || canonical_json(entity_id, invoice_id, seq, event_type, from, to, actor, payload, created_at))`.
4. Execute `extra(tx)` (e.g., inserting `validation_errors` or `outbox` rows).
5. Commit `tx`.

## 3. Multi-Layer Idempotency Checklist

- **API Requests**: `Idempotency-Key` + request SHA-256 hash: same key + same hash -> replay stored HTTP status/body; same key + different hash -> HTTP `422`.
- **Ingestion**: `ON CONFLICT (entity_id, source_system, source_txn_id, document_type, version) DO NOTHING RETURNING id`. On conflict, compare `raw_hash`; flag inequality as `DUPLICATE_CONFLICT` without overwriting.
- **Queue**: ID-only JSON payload (`invoice_id` / `submission_id`), `asynq.Unique(10*time.Minute)`, treat `asynq.ErrDuplicateTask` as `nil`.
- **PDF**: Deterministic object key `pdf/{entity}/{invoice_id}/{ubl_hash}.pdf`.
- **Webhook**: Outbox selected with `FOR UPDATE SKIP LOCKED`, signed with `X-InvoiceFlow-Signature` (HMAC-SHA256) and `X-InvoiceFlow-Event-Id`.

## Verification

Run:
```bash
go test -race ./internal/domain/... ./internal/audit/... ./internal/notify/... ./internal/ingest/...
```
