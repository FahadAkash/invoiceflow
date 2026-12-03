# InvoiceFlow + InvoiceIQ Guardrails

Strict operational **Do / Do Not** rules derived from [`docs/PROJECT_SPECIFICATION.md`](./docs/PROJECT_SPECIFICATION.md).

---

## 1. Architecture & Responsibility Boundaries

| Domain | DO | DO NOT |
| :--- | :--- | :--- |
| **Core vs AI** | Keep ingestion, mapping, rule validation, UBL serialization, batching, submission, polling, audit, and webhooks 100% deterministic. | Never allow InvoiceIQ to decide compliance, auto-edit canonical data, change invoice status, or call LHDN. |
| **System of Record** | Treat PostgreSQL as the sole source of truth; treat Redis as transient and rebuildable via reconciler sweeps. | Never store unrecoverable invoice state only in Redis or worker memory. |
| **Service Topology** | Isolate CPU-heavy `pdf:render` into its own `worker-pdf` pool so PDF spikes never starve `submit` or `poll` queues. | Never embed synchronous LHDN calls or synchronous PDF rendering inside `POST /invoices:batch`. |

---

## 2. Financial & Serialization Integrity

| Domain | DO | DO NOT |
| :--- | :--- | :--- |
| **Money Arithmetic** | Use `shopspring/decimal` in Go, `numeric` in PostgreSQL, and decimal strings in JSON payloads. | Never use `float32`, `float64`, or IEEE-754 float comparisons for monetary amounts, tax rates, or tolerances. |
| **Canonical Hashing** | Sort keys canonically before computing SHA-256 for `raw_hash`, `ubl_hash`, `request_hash`, and `audit_events.hash`. | Never hash Go `map[string]any` iteration order directly without deterministic marshaling. |
| **Timezones** | Store all timestamps in UTC (`timestamptz`, RFC 3339 UTC) and handle Malaysia (`UTC+8`) explicitly at display/date-window boundaries. | Never compare naive local timestamps against UTC database timestamps. |

---

## 3. State Machine, Concurrency & Idempotency

| Domain | DO | DO NOT |
| :--- | :--- | :--- |
| **State Transitions** | Guard every update with `WHERE id = $1 AND status = $expected` and verify `domain.CanTransition(from, to)` + `AtOrPast`. | Never issue unguarded `UPDATE invoices SET status = ...` statements. |
| **Batch Claiming** | Claim `READY_TO_SUBMIT` invoices using `ORDER BY created_at LIMIT $n FOR UPDATE SKIP LOCKED` under a per-entity Redis leader lock. | Never claim invoices without row locks or allow concurrent batchers per entity to double-batch the same invoice. |
| **Task Payloads** | Enqueue only UUID references (`invoice_id`, `submission_id`) with `asynq.Unique(...)`; treat `asynq.ErrDuplicateTask` as success. | Never serialize full invoice documents or PII inside Redis/Asynq payloads. |
| **Duplicate Ingestion** | Use `ON CONFLICT (entity_id, source_system, source_txn_id, document_type, version) DO NOTHING` and compare `raw_hash`. Flag mismatched hashes as `DUPLICATE_CONFLICT`. | Never silently overwrite an existing invoice when `raw_hash` differs. |

---

## 4. LHDN Integration & Failure Resilience

| Domain | DO | DO NOT |
| :--- | :--- | :--- |
| **Ambiguous Sends** | Commit `submissions.status = 'SENDING'` before calling LHDN; inspect `httptrace.WroteRequest` so post-write errors and `5xx` enter `UNKNOWN` -> `reconcile`. | Never blindly retry or re-submit an `UNKNOWN`, `5xx`, or post-write timed-out submission without querying LHDN first. |
| **Reconciliation Window** | Wait `RECONCILE_SAFETY_WINDOW` before reverting an unfound `UNKNOWN` submission to `PREPARED`. | Never treat absence of evidence from a single immediate lookup as proof the submission failed. |
| **Rate Limits (`429`)** | Pause the distributed Redis token bucket for `Retry-After` and reschedule via `asynq.ProcessIn` without decrementing retry budget. | Never feed HTTP `429` into retry exhaustion or dead-letter invoices due to upstream throttling. |
| **Spec Drift (`FR-33`)** | Emit `LHDN_UNKNOWN` alerts and preserve raw government errors whenever an unrecognized LHDN error code arrives. | Never swallow unknown LHDN error codes or silently map them to generic successes. |

---

## 5. Auditability, Security & RBAC

| Domain | DO | DO NOT |
| :--- | :--- | :--- |
| **Audit Chain** | Insert `audit_events` in the same DB transaction as every status change; maintain `prev_hash -> hash` per invoice and nightly `audit_checkpoints`. | Never grant `UPDATE` or `DELETE` on `audit_events` to the app DB user or drop `audit_block_mutation`. |
| **Webhooks** | Write `outbox` rows atomically inside state transitions; sign webhooks with `X-InvoiceFlow-Signature` (HMAC-SHA256 + timestamp) and `X-InvoiceFlow-Event-Id`. | Never fire webhooks outside the DB transaction or omit replay/signature headers. |
| **RBAC & Mutations** | Scope every SQL query by caller `entity_ids`; mask PII for `SRE`; require a non-empty `reason` recorded in `audit_events` for all mutations. | Never execute admin/operator changes without entity authorization and an audit reason. |
| **Secrets & SQL** | Load secrets via env/secret manager; use parameterized SQL (`$1, $2...`) only; keep rule engine operators fixed. | Never build dynamic SQL from rule JSON definitions or print tokens/credentials/PII to logs. |

---

## 6. InvoiceIQ AI Safety & Evaluation Gate

| Domain | DO | DO NOT |
| :--- | :--- | :--- |
| **Privacy** | Redact names, emails, phones, addresses (`CUSTOMER_n`) and TINs (`TIN_n`) before any LLM call; save redacted snapshot key. | Never send unredacted customer PII or multi-entity data to an LLM provider. |
| **Prompt Injection** | Wrap untrusted free-text fields (`description`, raw text) inside `<data>...</data>` tags with explicit system instructions to treat as data. | Never interpolate raw invoice descriptions into system instructions or give the LLM write tools. |
| **Output Verification** | Run `iq.Verify()` checking JSON schema, valid `ruleCode`, normalized context `Evidence`, banned compliance verdict regex, and `rules.Engine` dry-run on `proposedPatch`. Retry once, then emit `FALLBACK`. | Never display unverified LLM output or compliance verdicts (`compliant`, `non-compliant`, `legally valid`, `lawful`, `unlawful`). |
| **Eval Gate** | Gate prompt changes on the 220-case golden + adversarial set (`>= 90%` root-cause accuracy, `0` ungrounded evidence, `0` verdict language, `0` injection wins, `< 5%` fallback). | Never ship prompt or model updates without running `make eval`. |

---

## 7. Honesty, Attribution & Benchmarks

1. **Always attribute accurately**: State *"inspired by VivaSoft's published case study"*; never imply internal design knowledge or claim VivaSoft used generative AI.
2. **State environment boundaries**: Explicitly disclose that LHDN MyInvois is mocked, data is synthetic, and LHDN rules/limits must be verified against official MyInvois SDK docs before real use.
3. **Never conflate benchmark numbers**: Report our measured local benchmarks in `docs/benchmarks.md` separately from VivaSoft's published claims (3M+ monthly testimonial, 10M/month capacity, ~300k/day).
