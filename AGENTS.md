# AGENTS.md — InvoiceFlow + InvoiceIQ Engineering Instructions

This repository implements **InvoiceFlow** (a high-volume e-invoicing platform inspired by VivaSoft's Malaysian telecom case study) and **InvoiceIQ** (an advisory AI exception-investigation layer), built strictly from [`docs/PROJECT_SPECIFICATION.md`](./docs/PROJECT_SPECIFICATION.md).

> **Core Governing Principle: Deterministic Core, Advisory AI**
> Validation, tax/line arithmetic, compliance rule evaluation, state transitions, and tax-authority submissions are 100% deterministic code. InvoiceIQ explains failures and recommends actions with grounded evidence; it **never** decides compliance, **never** mutates invoices, and **never** submits to LHDN.

---

## 1. Repository Layout

```text
invoiceflow/
  cmd/
    api/          Echo v4 REST + SSE API server
    worker/       Asynq background worker (supports --queues=pdf isolation)
    scheduler/    Periodic batcher, reconciler sweeps, rule refresh, nightly jobs
    mock-lhdn/    Contract-shaped MyInvois simulator with fault injection
    mock-sap/     Synthetic billing-run generator + HMAC-verifying webhook receiver
    iq-eval/      220-case golden & adversarial InvoiceIQ evaluation runner
    loadgen/      Sustained & burst pipeline load benchmark tool
    seed/         Idempotent demo data seeder
  internal/
    domain/       Canonical invoice model, status state machine, decimal Money, RFC 7807 errors
    config/       Environment configuration (Section 14.6)
    ingest/       Batch/single REST ingestion, Idempotency-Key guard, NDJSON/CSV file drop
    transform/    Deterministic YAML source-to-canonical mapper (sap-v3)
    rules/        Versioned JSON rule engine + 19-code error catalog + golden fixture gate
    ubl/          UBL 2.1 JSON/XML builder + canonical stable-key SHA-256 hashing
    lhdn/         MyInvois HTTP client (httptrace), Redis token cache, limiter, circuit breaker
    submit/       SKIP LOCKED batcher, submit worker, UNKNOWN submission reconciliation
    poll/         Submission polling with exponential cap, LHDN_UNKNOWN spec-change alerts
    pdf/          Invoice PDF generator + validation-link QR code renderer
    notify/       Transactional outbox relay + HMAC-SHA256 webhook signer
    audit/        Per-invoice SHA-256 hash chain + full verification & nightly checkpoints
    store/        PostgreSQL (pgxpool), MinIO object store, and deterministic in-memory stores
    queue/        Asynq task definitions (ID-only payloads), unique enqueue, jittered backoff
    iq/           SQL context builder, PII redactor, LLM provider interface, verifier, patterns
    auth/         Local demo JWT/OIDC issuer + entity-scoped RBAC (5 roles + SYSTEM)
    obs/          Structured slog (PII-masked), 19 Prometheus metrics, OpenTelemetry tracing
  web/            React + Vite + TypeScript + Tailwind + TanStack Query/Table (3 portals)
  migrations/     Forward-only SQL migrations (0001_init, 0002_ai_tables, scale path docs)
  deploy/         Docker Compose stack, Dockerfiles, Prometheus/Grafana/Loki/OTel, Terraform GCP
  test/           integration/, chaos/ (C1-C11), load/, golden/ (220+ eval cases), contract/
  scripts/        demo/ (S1-S7) and track_tokens.py (TOKEN_CONSUMPTION.md generator)
  docs/           PROJECT_SPECIFICATION.md, benchmarks.md, architecture diagrams
```

---

## 2. Authoritative Commands

- `make test` — Run Go unit, property, contract, and in-memory chaos tests (`go test -race -count=1 ./...`) + React Vitest & production build.
- `make lint` — Run `go vet ./...`, `golangci-lint run ./...`, and frontend typecheck/lint.
- `make eval` — Run the 220-case InvoiceIQ golden & adversarial evaluation suite (`go run ./cmd/iq-eval`).
- `make load` — Run pipeline load profiles and write measured numbers to `docs/benchmarks.md`.
- `make tokens` — Regenerate `TOKEN_CONSUMPTION.md` from verified session/eval telemetry.
- `make up` / `make down` — Start or stop the full 15-service Docker Compose stack (`deploy/docker-compose.yml`).
- `make demo` — Execute Demo Scenarios `S1`–`S7` against the live Compose stack.

---

## 3. Non-Negotiable Engineering Guardrails (Do / Do Not)

### What TO DO
1. **Use exact decimal arithmetic everywhere** (`shopspring/decimal` in Go, `numeric` in PostgreSQL, string amounts in JSON).
2. **Enforce atomic state transitions**: always use `Store.Transition(...)` so state-guarded `UPDATE ... WHERE status = $expected`, `audit.Append(...)`, and outbox writes share one DB transaction.
3. **Keep Asynq task payloads ID-only** (`{"invoice_id": "..."}` or `{"submission_id": "..."}`), use `asynq.Unique`, and treat `asynq.ErrDuplicateTask` as success.
4. **Make every worker idempotent**: check `status.AtOrPast(target)` on `ErrStale`; return `nil` if work already completed.
5. **Reconcile ambiguous outcomes**: use `net/http/httptrace` (`WroteRequest`) so post-write network errors and HTTP `5xx` become `UNKNOWN` and run `reconcile` with `RECONCILE_SAFETY_WINDOW` before ever resending.
6. **Evaluate ALL validation rules** per invoice without short-circuiting so operators receive the full error list, and require positive + negative golden fixtures before activating any rule set.
7. **Require entity scoping + audit `reason`** on every user-facing query and mutating action (`PATCH /canonical`, `/versions`, `/cancel`, `/rule-sets`, `/dead-letter:retry`).
8. **Pseudonymize PII & tag untrusted text** (`CUSTOMER_n`, `TIN_n`, `<data>...</data>`) before calling any LLM, then enforce `iq.Verify()` (rule codes, exact context facts, banned compliance verdict regex, rule-engine dry-run patch) with `FALLBACK` template safety.
9. **Be strictly honest in docs and outputs**: cite VivaSoft as *inspired by*, keep synthetic data and Mock LHDN labeled clearly, distinguish 3M testimonial vs 10M stated capacity, and publish only measured local benchmarks.

### What NOT TO DO
1. **NEVER use `float32` or `float64`** for prices, tax amounts, rates, tolerances, or totals.
2. **NEVER let InvoiceIQ decide compliance, mutate invoice rows/statuses, or call LHDN**.
3. **NEVER blindly resend** a `5xx`, timeout, or `UNKNOWN` submission.
4. **NEVER count HTTP `429` rate limits against the task retry budget** or feed `429` into circuit failure counts in a way that burns retries; pause the distributed limiter using `Retry-After`.
5. **NEVER grant `UPDATE` or `DELETE` privileges on `audit_events`** to the application role or disable the `audit_block_mutation` trigger in production/normal tests.
6. **NEVER log raw PII** (customer names, emails, TINs in logs or SRE views) or commit secrets/API keys.
7. **NEVER skip canonical key-sorted serialization** before computing `ubl_hash` or `audit_events.hash`.

---

## 4. Skills & Customization Index

- **Project Rules**: [`.agents/rules/guardrails.md`](./.agents/rules/guardrails.md) and [`GUARDRAILS.md`](./GUARDRAILS.md).
- **Project Domain Skills (`.agents/skills/`)**:
  - `invoiceflow-pipeline-invariants`: State machine, atomic `Transition`, hash-chained audit, outbox, multi-layer idempotency.
  - `lhdn-ubl-and-rules`: Canonical model, YAML mapping, versioned JSON rule sets, 19 error codes, UBL 2.1 builder & QR URL.
  - `resilience-and-chaos`: Mock LHDN 10 fault modes, error classifier, limiter, circuit breaker, reconciliation, Chaos `C1`–`C11`.
  - `invoiceiq-eval-and-guardrails`: Context builder, PII redaction, prompt v1.0, deterministic `Verify()`, SQL spike clustering, 220-case eval gate.
  - `local-dev-and-verification`: Compose workflow, `S1`–`S7` demos, audit verification, load benchmarks, `TOKEN_CONSUMPTION.md`.
- **Installed Ecosystem Skills (`.agents/skills/` + global `cc-skills-golang`)**:
  - Go engineering (`cc-skills-golang` global plugin: `golang-database`, `golang-concurrency`, `golang-error-handling`, `golang-testing`, `golang-security`, `golang-observability`, etc.)
  - Docker & Postgres (`docker-build-strategies`, `docker-compose-patterns`, `docker-project-foundations`, `docker-destructive-guardrails`, `supabase-postgres-best-practices`)
  - Frontend & E2E (`vercel-react-best-practices`, `vercel-composition-patterns`, `web-design-guidelines`, `playwright-cli`)
  - Observability & Load (`prometheus`, `loki`, `tempo`, `k6`, `datasources-provisioning`)
