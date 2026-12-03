import React, { useState } from "react";
import { AlertTriangle, ShieldCheck } from "lucide-react";

const statusColors: Record<string, string> = {
  RECEIVED: "bg-slate-100 text-slate-700",
  TRANSFORMED: "bg-sky-100 text-sky-700",
  VALIDATED: "bg-indigo-100 text-indigo-700",
  READY_TO_SUBMIT: "bg-amber-100 text-amber-800",
  SUBMITTING: "bg-amber-200 text-amber-900",
  SUBMITTED: "bg-blue-100 text-blue-800",
  ACCEPTED: "bg-emerald-100 text-emerald-800",
  VALIDATION_FAILED: "bg-rose-100 text-rose-800",
  TRANSFORM_FAILED: "bg-rose-100 text-rose-800",
  REJECTED: "bg-red-100 text-red-800",
  CANCELLED: "bg-zinc-200 text-zinc-700"
};

export function StatusBadge({ status }: { status: string }) {
  const cls = statusColors[status] || "bg-slate-100 text-slate-700";
  return (
    <span className={`inline-flex items-center rounded-full px-2.5 py-0.5 text-xs font-semibold ${cls}`}>
      {status}
    </span>
  );
}

export function CircuitStateBadge({ state }: { state: string }) {
  const map: Record<string, string> = {
    CLOSED: "bg-emerald-100 text-emerald-800",
    HALF_OPEN: "bg-amber-100 text-amber-800",
    OPEN: "bg-red-100 text-red-800"
  };
  return (
    <span className={`inline-flex items-center gap-1 rounded-full px-3 py-1 text-xs font-bold ${map[state] || "bg-slate-100"}`}>
      <ShieldCheck className="h-3.5 w-3.5" />
      Circuit: {state}
    </span>
  );
}

export function DisclaimerBanner() {
  return (
    <div className="border-b border-amber-200 bg-amber-50 px-4 py-2 text-xs text-amber-900 flex items-center justify-between gap-4">
      <span className="flex items-center gap-2">
        <AlertTriangle className="h-4 w-4 text-amber-600 shrink-0" />
        <strong>Synthetic Demo Environment:</strong> Inspired by VivaSoft&apos;s published telecom case study. LHDN MyInvois is mocked, all invoice data is synthetic, and InvoiceIQ is advisory only (never decides compliance).
      </span>
    </div>
  );
}

interface ReasonDialogProps {
  open: boolean;
  title: string;
  auditConsequence: string;
  initialFieldPath?: string;
  initialNewValue?: string;
  showPatchFields?: boolean;
  onClose: () => void;
  onConfirm: (data: { reason: string; fieldPath?: string; newValue?: string }) => void;
}

export function ReasonDialog({
  open,
  title,
  auditConsequence,
  initialFieldPath = "",
  initialNewValue = "",
  showPatchFields = false,
  onClose,
  onConfirm
}: ReasonDialogProps) {
  const [reason, setReason] = useState("");
  const [fieldPath, setFieldPath] = useState(initialFieldPath);
  const [newValue, setNewValue] = useState(initialNewValue);

  React.useEffect(() => {
    setFieldPath(initialFieldPath);
    setNewValue(initialNewValue);
  }, [initialFieldPath, initialNewValue, open]);

  if (!open) return null;

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/50 p-4" role="dialog" aria-modal="true">
      <div className="w-full max-w-md rounded-xl bg-white p-6 shadow-xl">
        <h3 className="text-lg font-semibold text-slate-900">{title}</h3>
        <p className="mt-1 rounded-md bg-slate-100 p-2.5 text-xs text-slate-700">
          <strong>Audit consequence:</strong> {auditConsequence}
        </p>
        {showPatchFields && (
          <div className="mt-4 space-y-3">
            <div>
              <label className="block text-xs font-medium text-slate-700">Canonical Field Path</label>
              <input
                aria-label="Canonical Field Path"
                className="mt-1 w-full rounded-md border border-slate-300 px-3 py-1.5 text-sm"
                value={fieldPath}
                onChange={(e) => setFieldPath(e.target.value)}
              />
            </div>
            <div>
              <label className="block text-xs font-medium text-slate-700">New Value</label>
              <input
                aria-label="New Value"
                className="mt-1 w-full rounded-md border border-slate-300 px-3 py-1.5 text-sm"
                value={newValue}
                onChange={(e) => setNewValue(e.target.value)}
              />
            </div>
          </div>
        )}
        <div className="mt-4">
          <label className="block text-xs font-medium text-slate-700">Audit Reason (Required)</label>
          <textarea
            aria-label="Audit Reason"
            rows={3}
            className="mt-1 w-full rounded-md border border-slate-300 px-3 py-2 text-sm"
            placeholder="Explain why this operator action is being performed..."
            value={reason}
            onChange={(e) => setReason(e.target.value)}
          />
        </div>
        <div className="mt-5 flex justify-end gap-2">
          <button
            type="button"
            onClick={onClose}
            className="rounded-md border border-slate-300 px-3 py-1.5 text-sm font-medium text-slate-700 hover:bg-slate-50"
          >
            Cancel
          </button>
          <button
            type="button"
            disabled={!reason.trim()}
            onClick={() => {
              onConfirm({ reason: reason.trim(), fieldPath, newValue });
              setReason("");
            }}
            className="rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white disabled:opacity-40 hover:bg-indigo-700"
          >
            Confirm &amp; Record Audit
          </button>
        </div>
      </div>
    </div>
  );
}
