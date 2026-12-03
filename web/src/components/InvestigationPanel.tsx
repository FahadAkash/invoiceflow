import React from "react";
import { Sparkles, ThumbsUp, ThumbsDown, CheckCircle2 } from "lucide-react";
import type { AIInvestigation } from "../api/client";

interface InvestigationPanelProps {
  investigation?: AIInvestigation;
  loading?: boolean;
  onRequest: () => void;
  onFeedback: (fb: "HELPFUL" | "NOT_HELPFUL") => void;
  onApplyPatch: (fieldPath: string, newValue: string) => void;
}

export function InvestigationPanel({
  investigation,
  loading,
  onRequest,
  onFeedback,
  onApplyPatch
}: InvestigationPanelProps) {
  return (
    <div className="rounded-xl border border-indigo-200 bg-indigo-50/40 p-4">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Sparkles className="h-4 w-4 text-indigo-600" />
          <h4 className="font-semibold text-slate-900">InvoiceIQ Advisory Assistant</h4>
          <span className="rounded bg-indigo-100 px-2 py-0.5 text-[11px] font-medium text-indigo-800">
            AI-Generated (Advisory Only)
          </span>
        </div>
        <button
          type="button"
          onClick={onRequest}
          disabled={loading}
          className="rounded-md bg-indigo-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-700 disabled:opacity-50"
        >
          {loading ? "Investigating..." : "Explain This Failure"}
        </button>
      </div>

      {!investigation && (
        <p className="mt-2 text-xs text-slate-600">
          Click &ldquo;Explain This Failure&rdquo; to inspect grounded root causes, evidence chips, and dry-run verified correction suggestions.
        </p>
      )}

      {investigation && (
        <div className="mt-3 space-y-3">
          <div className="flex flex-wrap items-center gap-3 text-[11px] text-slate-500">
            <span>Status: <strong>{investigation.status}</strong></span>
            <span>Model: <code>{investigation.model}</code></span>
            <span>Prompt: <code>{investigation.promptVersion}</code></span>
            <span>Tokens: {investigation.tokensIn} in / {investigation.tokensOut} out</span>
          </div>

          {investigation.output && (
            <>
              <p className="rounded-md bg-white p-3 text-sm text-slate-800 border border-slate-200">
                {investigation.output.summary}
              </p>

              <div className="space-y-2">
                {investigation.output.rootCauses.map((rc, idx) => (
                  <div key={idx} className="rounded-md bg-white p-3 border border-slate-200 text-xs space-y-1.5">
                    <div className="flex items-center justify-between">
                      <span className="font-mono font-semibold text-rose-700">{rc.ruleCode}</span>
                      <span className="text-slate-500">Confidence: {rc.confidence}</span>
                    </div>
                    <p className="text-slate-700">{rc.explanation}</p>
                    <div className="flex flex-wrap gap-1.5 pt-1">
                      {rc.evidence.map((ev, eIdx) => (
                        <span key={eIdx} className="rounded bg-slate-100 px-2 py-0.5 font-mono text-[11px] text-slate-700">
                          {ev.source}:{ev.fieldPath} = {ev.value}
                        </span>
                      ))}
                    </div>
                  </div>
                ))}
              </div>

              <div className="space-y-2">
                {investigation.output.suggestedActions.map((act, idx) => (
                  <div key={idx} className="flex items-center justify-between gap-3 rounded-md bg-white p-3 border border-slate-200 text-xs">
                    <div>
                      <p className="font-medium text-slate-800">{act.action}</p>
                      <div className="mt-1 flex items-center gap-2 text-[11px] text-slate-500">
                        <span>Owner: {act.ownerRole}</span>
                        {act.dryRun && (
                          <span className="inline-flex items-center gap-1 rounded bg-emerald-100 px-2 py-0.5 text-emerald-800">
                            <CheckCircle2 className="h-3 w-3" />
                            Dry-run: {act.dryRun.outcome} ({act.dryRun.remainingErrors} remaining)
                          </span>
                        )}
                      </div>
                    </div>
                    {act.proposedPatch && (
                      <button
                        type="button"
                        onClick={() => onApplyPatch(act.proposedPatch!.fieldPath, act.proposedPatch!.newValue)}
                        className="shrink-0 rounded-md border border-indigo-600 px-2.5 py-1 text-xs font-medium text-indigo-700 hover:bg-indigo-50"
                      >
                        Apply as Correction
                      </button>
                    )}
                  </div>
                ))}
              </div>

              <div className="flex items-center gap-2 pt-1 text-xs text-slate-600">
                <span>Was this explanation helpful?</span>
                <button
                  type="button"
                  aria-label="Helpful"
                  onClick={() => onFeedback("HELPFUL")}
                  className={`rounded p-1 hover:bg-white ${investigation.feedback === "HELPFUL" ? "text-emerald-600" : ""}`}
                >
                  <ThumbsUp className="h-4 w-4" />
                </button>
                <button
                  type="button"
                  aria-label="Not Helpful"
                  onClick={() => onFeedback("NOT_HELPFUL")}
                  className={`rounded p-1 hover:bg-white ${investigation.feedback === "NOT_HELPFUL" ? "text-rose-600" : ""}`}
                >
                  <ThumbsDown className="h-4 w-4" />
                </button>
              </div>
            </>
          )}
        </div>
      )}
    </div>
  );
}
