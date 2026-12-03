---
name: resilience-and-chaos
description: >-
  Guides LHDN client error classification, httptrace WroteRequest detection, Redis distributed
  rate limiting, circuit breaking, UNKNOWN submission reconciliation, reconciler sweeps,
  Mock LHDN fault injection, and Chaos Scenarios C1-C11. Use when working on internal/lhdn,
  internal/submit, internal/poll, cmd/mock-lhdn, cmd/scheduler, or test/chaos.
---

# Resilience, Reconciliation & Chaos Engineering

Reference: `docs/PROJECT_SPECIFICATION.md` Sections 8.5, 10.4, 10.5.5–10.5.8, 10.5.12, 11.5–11.6, 14.2.

## 1. Error Classification (`internal/lhdn/errors.go`)

Use `net/http/httptrace.ClientTrace.WroteRequest` to determine `wrote`:
- `err != nil && wrote` -> `KindAmbiguous` -> mark submission `UNKNOWN` & enqueue `reconcile`.
- `err != nil && !wrote` -> `KindTransient` -> revert submission to `PREPARED` & retry with full jitter (`[0, min(10m, 2s * 2^n)]`).
- `status == 429` -> `KindRateLimited` -> pause distributed limiter for `Retry-After`, requeue with `ProcessIn(RetryAfter)`; **do not consume retry budget**.
- `status == 401` -> `KindAuth` -> invalidate cached token, refresh once, revert & retry.
- `status >= 500` -> `KindServer` -> feed circuit breaker AND treat as `UNKNOWN` (reconcile before resend per Section 11.5).
- `status >= 400` -> `KindRequest` -> mark submission `FAILED`, return `%w` wrapping `asynq.SkipRetry` (dead-letter + alert).

## 2. Circuit Breaker & Rate Limiter

- **Circuit Breaker**: Open after 5 consecutive failures OR >50% failure rate over 30s (min 20 requests). Open duration grows 30s -> 5m; single half-open probe.
- When open, `submit:send` requeues with delay without counting as task failure; invoices remain `READY_TO_SUBMIT`.
- **Reconciliation (`reconcile.go`)**: Query Mock LHDN recent submissions/documents by `codeNumber`. Adopt `lhdn_submission_uid` if found. Wait `RECONCILE_SAFETY_WINDOW` before reverting unfound `UNKNOWN` submissions back to `PREPARED`.

## 3. Reconciler Sweeps (`cmd/scheduler`)

Sweep every minute:
- `RECEIVED` / `TRANSFORMED` / `VALIDATED` > 2m -> re-enqueue `transform` / `validate` / `build`.
- `READY_TO_SUBMIT` > SLA while circuit closed -> alert.
- `submissions.status = 'SENDING'` > `SENDING_TIMEOUT` -> mark `UNKNOWN` + enqueue `reconcile`.
- `SUBMITTED` without pending poll -> re-enqueue `poll`.
- `ACCEPTED` with `pdf_status = 'PENDING'` > 5m -> re-enqueue `pdf`.
- `outbox` `PENDING` overdue -> alert.

## 4. Chaos Matrix (`C1`–`C11`)

Every scenario `C1`–`C11` (worker crash, 10m outage, ambiguous drop, Redis flush, DB restart, 10x replay, 429 storm, webhook outage, bad rule gate, `LHDN_UNKNOWN` code, audit tampering) MUST have deterministic automated verification in `test/chaos/`.
