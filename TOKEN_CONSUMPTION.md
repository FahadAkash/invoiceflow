# Project Token Consumption Report

This file records the **observed LLM token consumption** used to design, implement, test, and verify the **InvoiceFlow + InvoiceIQ** repository, alongside runtime token telemetry from the InvoiceIQ golden evaluation suite.

> **Last Generated (UTC)**: `2026-12-03T06:26:55Z`  
> **Telemetry Source**: `transcript.jsonl` (parsed by [`scripts/track_tokens.py`](./scripts/track_tokens.py))

---

## 1. Engineering & Build Session Token Consumption

| Metric | Observed Count | Notes |
| :--- | ---: | :--- |
| Model Planner Turns | `67` | Recorded `PLANNER_RESPONSE` turns up to report generation |
| Uncached Input Tokens | `1,110,640` | Fresh prompt / context tokens billed |
| Cache Read Tokens | `17,183,965` | Prompt-cache hit tokens across iterations |
| Output Tokens | `248,155` | Generated reasoning, plans, code, and tool calls |
| **Non-Cached Tokens (Input + Output)** | **`1,358,795`** | Uncached input + generated output |
| **Total Context Volume (Input + Cache Read + Output)** | **`18,542,760`** | Total tokens processed across all steps |

### Breakdown by Model

| Model | Calls | Uncached Input | Cache Read | Output | Total Context |
| :--- | ---: | ---: | ---: | ---: | ---: |
| `gemini-4-hydrogen-xhigh` | `67` | `1,110,640` | `17,183,965` | `248,155` | `18,542,760` |

- **Session Window (UTC)**: `2026-12-03T05:02:47Z` -> `2026-12-03T06:26:31Z`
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
