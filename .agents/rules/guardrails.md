# InvoiceFlow Project Guardrails (Always-Active Rules)

1. **Deterministic Core, Advisory AI**: Never let `internal/iq` mutate invoices, approve submissions, call LHDN, or emit legal compliance verdicts (`compliant`, `non-compliant`, `legally valid`, `lawful`, `unlawful`).
2. **No Floating-Point Money**: All currency, tax, unit price, quantity, tolerance, and total math MUST use `shopspring/decimal`, PostgreSQL `numeric`, and JSON string serialization.
3. **Atomic State + Audit + Outbox**: Every invoice status change MUST use `Store.Transition(...)` with `WHERE id = $1 AND status = $expected`, `audit.Append(...)`, and transactional `outbox` inserts inside one DB transaction.
4. **Ambiguous Submission Safety**: Never blind-resend on `5xx`, connection drop after `httptrace.WroteRequest`, or `UNKNOWN`. Reconcile via LHDN lookup and wait `RECONCILE_SAFETY_WINDOW` before reverting to `PREPARED`.
5. **ID-Only Tasks**: Enqueue only `{invoice_id}` or `{submission_id}` with `asynq.Unique`; handle `ErrDuplicateTask` as success and `ErrStale` via `AtOrPast`.
6. **Complete Validation & Fixture Gate**: Evaluate all active rules without short-circuiting; reject activating any rule set lacking passing + failing golden fixtures for every rule.
7. **PII & Prompt-Injection Defense**: Pseudonymize PII via `iq.Redact`, wrap free text in `<data>` tags, run `iq.Verify()` + dry-run rule check, and fall back to deterministic templates on repeated failure.
8. **Entity-Scoped RBAC & Audit Reasons**: Enforce Section 11.4 role matrix and `entity_ids` filtering on every endpoint; require non-empty `reason` on all mutations.
9. **Honest Claims**: Always mark LHDN as mocked, data as synthetic, and local benchmarks as measured rather than published VivaSoft figures.
