# InvoiceFlow + InvoiceIQ

> **Attribution & Scope Notice (Section 16.3):**
> - **Inspired by** VivaSoft's published case study (*Automating 10M Monthly Invoices for Malaysia's Leading Telecom*) — this repository is an independent reconstruction from public claims and does **not** represent VivaSoft's internal code or claim they used generative AI.
> - **10M/month (~300,000/day)** is VivaSoft's stated platform capacity; **>3M/month** is the published client testimonial. All local throughput/latency figures in [`docs/benchmarks.md`](./docs/benchmarks.md) are **our measured numbers** clearly separated from published claims.
> - **Mocked External Authority & Synthetic Data:** LHDN MyInvois is simulated by `cmd/mock-lhdn` using synthetic test data only. Verify all official rules, limits, TIN formats, and schemas against [https://sdk.myinvois.hasil.gov.my/](https://sdk.myinvois.hasil.gov.my/) before any real-world usage.
> - **Deterministic Core, Advisory AI:** Validation, compliance rule checks, state transitions, and submissions are 100% deterministic Go code. **InvoiceIQ** explains errors and recommends human-approved corrections; it **never** decides legal compliance, mutates invoices, or submits to LHDN.

---

## Architecture Overview

```mermaid
flowchart LR
  SAP["Mock SAP / File Drop"] -->|REST 202 / NDJSON / CSV| API["API (Echo v4)"]
  API -->|One Txn: Invoice + Audit + Outbox| PG[("PostgreSQL")]
  API -->|ID-Only Tasks| REDIS[("Redis / Asynq")]
  SCHED["Scheduler (Batcher + Reconciler)"] --> PG
  SCHED --> REDIS
  REDIS --> WORKERS["Workers (core / submit / poll / notify / ai)"]
  REDIS --> PDFW["PDF Worker Pool (Isolated)"]
  WORKERS --> PG
  WORKERS --> MINIO[("MinIO Object Store")]
  WORKERS -->|httptrace + Breaker + Limiter| LHDN["Mock LHDN (Fault Injection)"]
  WORKERS -->|HMAC-SHA256 Outbox| WH["Webhook Receiver"]
  PDFW --> MINIO
  WEB["React Portals (Business / Ops SSE / CS)"] --> API
  OBS["Prometheus + Grafana + Loki + OTel + Asynqmon"] --> API
```

### 11-State Invoice Lifecycle

```mermaid
stateDiagram-v2
  [*] --> RECEIVED
  RECEIVED --> TRANSFORMED
  RECEIVED --> TRANSFORM_FAILED
  TRANSFORM_FAILED --> RECEIVED: Operator Fix
  TRANSFORMED --> VALIDATED
  TRANSFORMED --> VALIDATION_FAILED
  VALIDATION_FAILED --> VALIDATED: Revalidate
  VALIDATION_FAILED --> CANCELLED: Void
  VALIDATED --> READY_TO_SUBMIT: UBL + SHA-256
  READY_TO_SUBMIT --> SUBMITTING: SKIP LOCKED Batcher
  SUBMITTING --> SUBMITTED: LHDN Intake OK
  SUBMITTING --> REJECTED: Intake Reject
  SUBMITTING --> READY_TO_SUBMIT: Pre-Send Revert
  SUBMITTED --> ACCEPTED: Poll Valid (+PDF +Outbox)
  SUBMITTED --> REJECTED: Poll Invalid (+InvoiceIQ)
  ACCEPTED --> CANCELLED: LHDN Cancel
```

---

## Governance, Guardrails, Skills & Token Accounting

- **Agent Instructions**: [`AGENTS.md`](./AGENTS.md)
- **Engineering Guardrails (Do / Do Not)**: [`GUARDRAILS.md`](./GUARDRAILS.md) & [`.agents/rules/guardrails.md`](./.agents/rules/guardrails.md)
- **Build & Eval Token Consumption Report**: [`TOKEN_CONSUMPTION.md`](./TOKEN_CONSUMPTION.md) (generated from exact observed session/eval telemetry via [`scripts/track_tokens.py`](./scripts/track_tokens.py))
- **Architecture Specification**: [`docs/PROJECT_SPECIFICATION.md`](./docs/PROJECT_SPECIFICATION.md)
- **Measured Benchmarks**: [`docs/benchmarks.md`](./docs/benchmarks.md)
- **Project Skills (`.agents/skills/`)**:
  - **Custom spec-driven skills**: `invoiceflow-pipeline-invariants`, `lhdn-ubl-and-rules`, `resilience-and-chaos`, `invoiceiq-eval-and-guardrails`, `local-dev-and-verification`
  - **Installed online ecosystem skills**: `docker/*`, `supabase-postgres-best-practices`, `vercel-react-best-practices`, `vercel-composition-patterns`, `web-design-guidelines`, `prometheus`, `loki`, `tempo`, `k6`, `datasources-provisioning`, `playwright-cli` (complementing global `cc-skills-golang`)

---

## Quick Start

### 1. Run Offline Verification (No Docker Required)

**Linux / macOS / CI (`make`):**
```bash
make test     # Go unit, property, contract, chaos C1-C11 + React build & Vitest
make eval     # 220-case InvoiceIQ golden & adversarial prompt-injection evaluation
make load     # Measure local throughput/latency into docs/benchmarks.md
make lint     # go vet + frontend typecheck
```

**Windows PowerShell:**
```powershell
.\scripts\dev.ps1 -Task test
.\scripts\dev.ps1 -Task eval
.\scripts\dev.ps1 -Task load
.\scripts\dev.ps1 -Task lint
```

### 2. Run Full 15-Service Stack with Docker Compose

Ensure Docker Desktop is running, then:
```bash
make up       # Starts PostgreSQL, Redis, MinIO, API, Workers, Scheduler, Mock LHDN/SAP, Web, Grafana, Prometheus, Loki, OTel, Asynqmon
make demo     # Runs demo scenarios S1-S7
make down
```

Default local endpoints when running Compose:
- **Web Portals (Business / Ops / CS)**: `http://localhost:3000`
- **API & Prometheus Metrics**: `http://localhost:8080/healthz`, `http://localhost:8080/metrics`
- **Grafana Dashboards (5 pre-provisioned)**: `http://localhost:3001` (`admin` / `admin`)
- **Prometheus**: `http://localhost:9090` | **Asynqmon**: `http://localhost:8082`
- **Mock LHDN & Fault Admin**: `http://localhost:8090/admin/faults`
- **Mock SAP & Webhook Log**: `http://localhost:8091/admin/webhooks`

---

## Key Engineering Highlights

- **Exact Financial Decimal Math**: End-to-end `shopspring/decimal`, PostgreSQL `numeric`, JSON decimal strings, and `rapid` property-based verification (zero floats).
- **Tamper-Evident Audit Log**: Hash-chained `audit_events` inserted in the exact same PostgreSQL transaction as every state transition, backed by `audit_block_mutation()` trigger, verification API (`GET /api/v1/audit/verify`), and nightly checkpoints.
- **Multi-Layer Idempotency**: `Idempotency-Key` body hashing, `ON CONFLICT DO NOTHING` + `raw_hash` conflict detection (`DUPLICATE_CONFLICT`), ID-only `asynq.Unique` tasks, state-guarded SQL `UPDATE ... WHERE status = $expected`, and `FOR UPDATE SKIP LOCKED` batch claiming & outbox delivery.
- **Ambiguous Network Protection**: `net/http/httptrace` `WroteRequest` classification turns post-write drops and `5xx` into `UNKNOWN` submissions reconciled against LHDN before any resend.
- **InvoiceIQ Guardrails**: PII pseudonymization (`CUSTOMER_n`, `TIN_n`), `<data>` untrusted text tags, deterministic `Verify()` blocking ungrounded evidence and compliance-verdict language, rule-engine dry-run patch validation, SQL spike grouping, and a 220-case golden + adversarial CI evaluation gate.
