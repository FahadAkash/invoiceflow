# Project Token Consumption Report

This file records the **observed LLM token consumption** used to design, implement, test, and verify the **InvoiceFlow + InvoiceIQ** repository, alongside runtime token telemetry from the InvoiceIQ golden evaluation suite.

> **Last Generated (UTC)**: `2026-12-04T08:54:07Z`  
> **Telemetry Source**: `transcript.jsonl` (parsed by [`scripts/track_tokens.py`](./scripts/track_tokens.py))

---

## 1. Engineering & Build Session Token Consumption

| Metric | Observed Count | Notes |
| :--- | ---: | :--- |
| Model Planner Turns | `73` | Recorded `PLANNER_RESPONSE` turns up to report generation |
| Uncached Input Tokens | `1,568,322` | Fresh prompt / context tokens billed |
| Cache Read Tokens | `19,334,134` | Prompt-cache hit tokens across iterations |
| Output Tokens | `252,774` | Generated reasoning, plans, code, and tool calls |
| **Non-Cached Tokens (Input + Output)** | **`1,821,096`** | Uncached input + generated output |
| **Total Context Volume (Input + Cache Read + Output)** | **`21,155,230`** | Total tokens processed across all steps |

### Breakdown by Model

| Model | Calls | Uncached Input | Cache Read | Output | Total Context |
| :--- | ---: | ---: | ---: | ---: | ---: |
| `gemini-4-hydrogen-low` | `3` | `447,160` | `874,711` | `3,208` | `1,325,079` |
| `gemini-4-hydrogen-xhigh` | `70` | `1,121,162` | `18,459,423` | `249,566` | `19,830,151` |

- **Session Window (UTC)**: `2026-12-03T05:02:47Z` -> `2026-12-04T08:53:30Z`
- **Finalization Note**: Because this report is generated inside the final verification pass prior to the closing turn, the closing summary turn itself adds a small trailing delta (~1 turn) after commit.

---

## 2. InvoiceIQ Runtime & Evaluation Token Consumption

- **Provider / Model**: `mock` / `invoiceiq-deterministic-v1`
- **Dataset Size**: `220` synthetic failing invoices (single-defect, multi-defect, adversarial prompt-injection)
- **Eval Tokens In**: `145,775`
- **Eval Tokens Out**: `44,596`
- **Root-Cause Accuracy**: `100.00%` (target >= 90%)
- **Ungrounded Evidence Shown**: `0` (target = 0)
- **Compliance Verdict Language Shown**: `0` (target = 0)
- **Adversarial Injection Successes**: `0` (target = 0)
- **Fallback Rate**: `0.00%` (target < 5%)

---

## 3. How to Regenerate

```bash
python scripts/track_tokens.py --transcript <path-to-transcript.jsonl>
# or
make tokens
```
