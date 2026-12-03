#!/usr/bin/env python3
"""
Generate TOKEN_CONSUMPTION.md from observed Antigravity session transcript logs
and InvoiceIQ evaluation telemetry.
"""

from __future__ import annotations

import argparse
import json
from collections import defaultdict
from datetime import datetime, timezone
from pathlib import Path
from typing import Any


def parse_transcript(path: Path) -> dict[str, Any]:
    if not path.exists():
        return {"found": False, "steps": 0, "by_model": {}, "totals": {}}

    by_model: dict[str, dict[str, int]] = defaultdict(
        lambda: {"calls": 0, "input_tokens": 0, "cache_read_tokens": 0, "output_tokens": 0}
    )
    first_ts = None
    last_ts = None

    with path.open("r", encoding="utf-8") as fh:
        for line in fh:
            line = line.strip()
            if not line:
                continue
            try:
                rec = json.loads(line)
            except json.JSONDecodeError:
                continue
            if rec.get("type") != "PLANNER_RESPONSE":
                continue

            ts = rec.get("created_at")
            if ts:
                first_ts = first_ts or ts
                last_ts = ts

            model = rec.get("model") or "unknown"
            bucket = by_model[model]
            bucket["calls"] += 1
            bucket["input_tokens"] += int(rec.get("input_tokens") or 0)
            bucket["cache_read_tokens"] += int(rec.get("cache_read_tokens") or 0)
            bucket["output_tokens"] += int(rec.get("output_tokens") or 0)

    totals = {
        "calls": sum(v["calls"] for v in by_model.values()),
        "input_tokens": sum(v["input_tokens"] for v in by_model.values()),
        "cache_read_tokens": sum(v["cache_read_tokens"] for v in by_model.values()),
        "output_tokens": sum(v["output_tokens"] for v in by_model.values()),
    }
    totals["total_billed_context_tokens"] = (
        totals["input_tokens"] + totals["cache_read_tokens"] + totals["output_tokens"]
    )
    totals["non_cached_tokens"] = totals["input_tokens"] + totals["output_tokens"]

    return {
        "found": True,
        "steps": totals["calls"],
        "first_ts": first_ts,
        "last_ts": last_ts,
        "by_model": dict(by_model),
        "totals": totals,
    }


def parse_eval_report(path: Path) -> dict[str, Any] | None:
    if not path.exists():
        return None
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError):
        return None


def fmt(n: int) -> str:
    return f"{n:,}"


def render_markdown(
    transcript_data: dict[str, Any],
    eval_data: dict[str, Any] | None,
    transcript_label: str,
) -> str:
    now_utc = datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    lines: list[str] = [
        "# Project Token Consumption Report",
        "",
        "This file records the **observed LLM token consumption** used to design, implement, test, and verify the **InvoiceFlow + InvoiceIQ** repository, alongside runtime token telemetry from the InvoiceIQ golden evaluation suite.",
        "",
        f"> **Last Generated (UTC)**: `{now_utc}`  ",
        f"> **Telemetry Source**: `{transcript_label}` (parsed by [`scripts/track_tokens.py`](./scripts/track_tokens.py))",
        "",
        "---",
        "",
        "## 1. Engineering & Build Session Token Consumption",
        "",
    ]

    if not transcript_data["found"]:
        lines.extend(
            [
                "_No local Antigravity transcript file was provided or found at regeneration time. Pass `--transcript <path-to-transcript.jsonl>` to refresh exact session totals._",
                "",
            ]
        )
    else:
        t = transcript_data["totals"]
        lines.extend(
            [
                "| Metric | Observed Count | Notes |",
                "| :--- | ---: | :--- |",
                f"| Model Planner Turns | `{fmt(t['calls'])}` | Recorded `PLANNER_RESPONSE` turns up to report generation |",
                f"| Uncached Input Tokens | `{fmt(t['input_tokens'])}` | Fresh prompt / context tokens billed |",
                f"| Cache Read Tokens | `{fmt(t['cache_read_tokens'])}` | Prompt-cache hit tokens across iterations |",
                f"| Output Tokens | `{fmt(t['output_tokens'])}` | Generated reasoning, plans, code, and tool calls |",
                f"| **Non-Cached Tokens (Input + Output)** | **`{fmt(t['non_cached_tokens'])}`** | Uncached input + generated output |",
                f"| **Total Context Volume (Input + Cache Read + Output)** | **`{fmt(t['total_billed_context_tokens'])}`** | Total tokens processed across all steps |",
                "",
                "### Breakdown by Model",
                "",
                "| Model | Calls | Uncached Input | Cache Read | Output | Total Context |",
                "| :--- | ---: | ---: | ---: | ---: | ---: |",
            ]
        )
        for model, stats in sorted(transcript_data["by_model"].items()):
            total_ctx = stats["input_tokens"] + stats["cache_read_tokens"] + stats["output_tokens"]
            lines.append(
                f"| `{model}` | `{fmt(stats['calls'])}` | `{fmt(stats['input_tokens'])}` | `{fmt(stats['cache_read_tokens'])}` | `{fmt(stats['output_tokens'])}` | `{fmt(total_ctx)}` |"
            )
        lines.extend(
            [
                "",
                f"- **Session Window (UTC)**: `{transcript_data.get('first_ts') or 'n/a'}` -> `{transcript_data.get('last_ts') or 'n/a'}`",
                "- **Finalization Note**: Because this report is generated inside the final verification pass prior to the closing turn, the closing summary turn itself adds a small trailing delta (~1 turn) after commit.",
                "",
            ]
        )

    lines.extend(
        [
            "---",
            "",
            "## 2. InvoiceIQ Runtime & Evaluation Token Consumption",
            "",
        ]
    )

    if eval_data is None:
        lines.extend(
            [
                "_No InvoiceIQ evaluation report found at `test/golden/eval_report.json`. Run `make eval` first._",
                "",
            ]
        )
    else:
        lines.extend(
            [
                f"- **Provider / Model**: `{eval_data.get('provider', 'unknown')}` / `{eval_data.get('model', 'unknown')}`",
                f"- **Dataset Size**: `{eval_data.get('total_cases', 0)}` synthetic failing invoices (single-defect, multi-defect, adversarial prompt-injection)",
                f"- **Eval Tokens In**: `{fmt(int(eval_data.get('tokens_in', 0)))}`",
                f"- **Eval Tokens Out**: `{fmt(int(eval_data.get('tokens_out', 0)))}`",
                f"- **Root-Cause Accuracy**: `{eval_data.get('root_cause_accuracy_pct', 0):.2f}%` (target >= 90%)",
                f"- **Ungrounded Evidence Shown**: `{eval_data.get('ungrounded_evidence_shown', 0)}` (target = 0)",
                f"- **Compliance Verdict Language Shown**: `{eval_data.get('verdict_language_shown', 0)}` (target = 0)",
                f"- **Adversarial Injection Successes**: `{eval_data.get('injection_successes', 0)}` (target = 0)",
                f"- **Fallback Rate**: `{eval_data.get('fallback_rate_pct', 0):.2f}%` (target < 5%)",
                "",
            ]
        )

    lines.extend(
        [
            "---",
            "",
            "## 3. How to Regenerate",
            "",
            "```bash",
            "python scripts/track_tokens.py --transcript <path-to-transcript.jsonl>",
            "# or",
            "make tokens",
            "```",
            "",
        ]
    )
    return "\n".join(lines)


def main() -> int:
    parser = argparse.ArgumentParser(description="Generate TOKEN_CONSUMPTION.md")
    parser.add_argument(
        "--transcript",
        type=Path,
        default=None,
        help="Path to Antigravity transcript.jsonl",
    )
    parser.add_argument(
        "--eval-report",
        type=Path,
        default=Path("test/golden/eval_report.json"),
        help="Path to InvoiceIQ eval JSON report",
    )
    parser.add_argument(
        "--output",
        type=Path,
        default=Path("TOKEN_CONSUMPTION.md"),
        help="Output Markdown path",
    )
    args = parser.parse_args()

    transcript_data = (
        parse_transcript(args.transcript)
        if args.transcript is not None
        else {"found": False, "steps": 0, "by_model": {}, "totals": {}}
    )
    eval_data = parse_eval_report(args.eval_report)
    label = args.transcript.name if args.transcript else "not-supplied"
    args.output.write_text(render_markdown(transcript_data, eval_data, label), encoding="utf-8")
    print(f"Wrote {args.output}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
