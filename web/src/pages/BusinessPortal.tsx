import React, { useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { flexRender, getCoreRowModel, useReactTable, type ColumnDef } from "@tanstack/react-table";
import { useVirtualizer } from "@tanstack/react-virtual";
import { Download, FileCheck2, ShieldAlert, CheckCircle2 } from "lucide-react";
import { apiFetch, type AIInvestigation, type AIPattern, type AuditEvent, type Invoice, type Session, type ValidationError } from "../api/client";
import { ReasonDialog, StatusBadge } from "../components/Common";
import { InvestigationPanel } from "../components/InvestigationPanel";

export function BusinessPortal({ session }: { session: Session }) {
  const qc = useQueryClient();
  const [tab, setTab] = useState<"overview" | "invoices" | "patterns" | "admin">("overview");
  const [statusFilter, setStatusFilter] = useState("");
  const [searchNum, setSearchNum] = useState("");
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [dialog, setDialog] = useState<{
    mode: "patch" | "cancel" | "rule";
    fieldPath?: string;
    newValue?: string;
    targetVersion?: string;
  } | null>(null);
  const [investigation, setInvestigation] = useState<AIInvestigation | undefined>();
  const [iqLoading, setIqLoading] = useState(false);

  const overviewQ = useQuery({
    queryKey: ["overview", session.role],
    queryFn: () => apiFetch<{ total: number; acceptanceRate: number; countsByStatus: Record<string, number> }>("/overview", session.accessToken)
  });

  const invoicesQ = useQuery({
    queryKey: ["invoices", statusFilter, searchNum, session.role],
    queryFn: () => {
      const p = new URLSearchParams({ limit: "200" });
      if (statusFilter) p.set("status", statusFilter);
      if (searchNum) p.set("invoiceNumber", searchNum);
      return apiFetch<{ items: Invoice[] }>(`/invoices?${p.toString()}`, session.accessToken);
    }
  });

  const detailQ = useQuery({
    queryKey: ["invoice-detail", selectedId],
    enabled: !!selectedId,
    queryFn: () => apiFetch<{ invoice: Invoice; errors: ValidationError[] }>(`/invoices/${selectedId}`, session.accessToken)
  });

  const timelineQ = useQuery({
    queryKey: ["invoice-timeline", selectedId],
    enabled: !!selectedId && (session.role === "FINANCE" || session.role === "AUDITOR" || session.role === "ADMIN"),
    queryFn: () =>
      apiFetch<{ events: AuditEvent[]; chainVerification: { valid: boolean; eventCount: number } }>(
        `/invoices/${selectedId}/timeline`,
        session.accessToken
      )
  });

  const patternsQ = useQuery({
    queryKey: ["ai-patterns", session.role],
    enabled: tab === "patterns" && (session.role === "FINANCE" || session.role === "SRE" || session.role === "ADMIN"),
    queryFn: () => apiFetch<{ items: AIPattern[] }>("/ai/patterns", session.accessToken)
  });

  const rulesQ = useQuery({
    queryKey: ["rule-sets", session.role],
    enabled: tab === "admin" && session.role === "ADMIN",
    queryFn: () => apiFetch<{ items: Array<{ version: string; status: string; effectiveFrom: string }> }>("/rule-sets", session.accessToken)
  });

  const columns = useMemo<ColumnDef<Invoice>[]>(
    () => [
      { header: "Invoice #", accessorFn: (r) => r.invoiceNumber || r.sourceTxnId },
      { header: "Type", accessorKey: "documentType" },
      { header: "Source", accessorKey: "sourceSystem" },
      {
        header: "Status",
        cell: ({ row }) => <StatusBadge status={row.original.status} />
      },
      { header: "Gross", accessorFn: (r) => (r.canonical ? `${r.canonical.totals.gross} ${r.canonical.currency}` : "-") },
      { header: "PDF", accessorKey: "pdfStatus" },
      { header: "Updated", accessorFn: (r) => new Date(r.updatedAt).toLocaleString() }
    ],
    []
  );

  const items = invoicesQ.data?.items ?? [];
  const table = useReactTable({ data: items, columns, getCoreRowModel: getCoreRowModel() });
  const parentRef = useRef<HTMLDivElement>(null);
  const rows = table.getRowModel().rows;
  const rowVirtualizer = useVirtualizer({
    count: rows.length,
    getScrollElement: () => parentRef.current,
    estimateSize: () => 44,
    overscan: 8
  });

  const triggerIQ = async () => {
    if (!selectedId) return;
    setIqLoading(true);
    try {
      const res = await apiFetch<AIInvestigation>(`/invoices/${selectedId}/investigations`, session.accessToken, { method: "POST" });
      setInvestigation(res);
    } finally {
      setIqLoading(false);
    }
  };

  const handleConfirmDialog = async (data: { reason: string; fieldPath?: string; newValue?: string }) => {
    if (!dialog) return;
    if (dialog.mode === "patch" && selectedId) {
      await apiFetch(`/invoices/${selectedId}/canonical`, session.accessToken, {
        method: "PATCH",
        body: JSON.stringify({
          reason: data.reason,
          patch: { fieldPath: data.fieldPath, newValue: data.newValue }
        })
      });
      await qc.invalidateQueries({ queryKey: ["invoice-detail", selectedId] });
      await qc.invalidateQueries({ queryKey: ["invoice-timeline", selectedId] });
      await qc.invalidateQueries({ queryKey: ["invoices"] });
    } else if (dialog.mode === "cancel" && selectedId) {
      await apiFetch(`/invoices/${selectedId}/cancel`, session.accessToken, {
        method: "POST",
        body: JSON.stringify({ reason: data.reason })
      });
      await qc.invalidateQueries({ queryKey: ["invoice-detail", selectedId] });
      await qc.invalidateQueries({ queryKey: ["invoices"] });
    }
    setDialog(null);
  };

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4 border-b border-slate-200 pb-3">
        <div className="flex gap-2">
          {(["overview", "invoices", "patterns", "admin"] as const).map((t) => {
            if (t === "admin" && session.role !== "ADMIN") return null;
            if (t === "patterns" && session.role === "AUDITOR") return null;
            return (
              <button
                key={t}
                type="button"
                onClick={() => setTab(t)}
                className={`rounded-md px-3 py-1.5 text-sm font-medium capitalize ${
                  tab === t ? "bg-indigo-600 text-white" : "bg-white text-slate-700 border border-slate-200 hover:bg-slate-50"
                }`}
              >
                {t === "patterns" ? "AI Patterns" : t}
              </button>
            );
          })}
        </div>
        {session.role === "FINANCE" && (
          <a
            href={`/api/v1/exports/invoices.csv?status=${encodeURIComponent(statusFilter)}&token=${encodeURIComponent(session.accessToken)}`}
            className="inline-flex items-center gap-1.5 rounded-md border border-slate-300 bg-white px-3 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-50"
          >
            <Download className="h-3.5 w-3.5" />
            Export CSV
          </a>
        )}
      </div>

      {tab === "overview" && (
        <div className="grid gap-4 sm:grid-cols-3">
          <div className="rounded-xl bg-white p-5 shadow-sm border border-slate-200">
            <p className="text-xs font-medium text-slate-500">Total Tracked Invoices</p>
            <p className="mt-1 text-3xl font-bold text-slate-900">{overviewQ.data?.total ?? 0}</p>
          </div>
          <div className="rounded-xl bg-white p-5 shadow-sm border border-slate-200">
            <p className="text-xs font-medium text-slate-500">Acceptance Rate</p>
            <p className="mt-1 text-3xl font-bold text-emerald-600">{(overviewQ.data?.acceptanceRate ?? 0).toFixed(1)}%</p>
          </div>
          <div className="rounded-xl bg-white p-5 shadow-sm border border-slate-200">
            <p className="text-xs font-medium text-slate-500">Status Distribution</p>
            <div className="mt-2 flex flex-wrap gap-1.5">
              {Object.entries(overviewQ.data?.countsByStatus ?? {}).map(([st, cnt]) => (
                <span key={st} className="rounded bg-slate-100 px-2 py-0.5 text-xs text-slate-700">
                  {st}: <strong>{cnt}</strong>
                </span>
              ))}
            </div>
          </div>
        </div>
      )}

      {tab === "invoices" && (
        <div className="grid gap-6 lg:grid-cols-12">
          <div className="lg:col-span-7 space-y-3">
            <div className="flex flex-wrap gap-2">
              <input
                aria-label="Filter invoice number"
                placeholder="Search invoice number..."
                className="rounded-md border border-slate-300 bg-white px-3 py-1.5 text-sm"
                value={searchNum}
                onChange={(e) => setSearchNum(e.target.value)}
              />
              <select
                aria-label="Filter status"
                className="rounded-md border border-slate-300 bg-white px-3 py-1.5 text-sm"
                value={statusFilter}
                onChange={(e) => setStatusFilter(e.target.value)}
              >
                <option value="">All Statuses</option>
                {["RECEIVED", "TRANSFORMED", "VALIDATED", "READY_TO_SUBMIT", "SUBMITTED", "ACCEPTED", "VALIDATION_FAILED", "REJECTED", "CANCELLED"].map((s) => (
                  <option key={s} value={s}>{s}</option>
                ))}
              </select>
            </div>

            <div ref={parentRef} className="h-[460px] overflow-auto rounded-xl border border-slate-200 bg-white shadow-sm">
              <table className="w-full text-left text-xs">
                <thead className="sticky top-0 bg-slate-100 text-slate-700">
                  {table.getHeaderGroups().map((hg) => (
                    <tr key={hg.id}>
                      {hg.headers.map((h) => (
                        <th key={h.id} className="px-3 py-2 font-semibold">
                          {flexRender(h.column.columnDef.header, h.getContext())}
                        </th>
                      ))}
                    </tr>
                  ))}
                </thead>
                <tbody>
                  {rows.length === 0 ? (
                    <tr><td colSpan={7} className="p-6 text-center text-slate-500">No invoices match current filters.</td></tr>
                  ) : (
                    rowVirtualizer.getVirtualItems().map((vr) => {
                      const row = rows[vr.index];
                      return (
                        <tr
                          key={row.id}
                          onClick={() => {
                            setSelectedId(row.original.id);
                            setInvestigation(undefined);
                          }}
                          className={`cursor-pointer border-t border-slate-100 hover:bg-indigo-50/40 ${
                            selectedId === row.original.id ? "bg-indigo-50" : ""
                          }`}
                        >
                          {row.getVisibleCells().map((cell) => (
                            <td key={cell.id} className="px-3 py-2.5">
                              {flexRender(cell.column.columnDef.cell, cell.getContext())}
                            </td>
                          ))}
                        </tr>
                      );
                    })
                  )}
                </tbody>
              </table>
            </div>
          </div>

          <div className="lg:col-span-5">
            {!selectedId || !detailQ.data ? (
              <div className="rounded-xl border border-dashed border-slate-300 bg-white p-8 text-center text-sm text-slate-500">
                Select an invoice to view canonical data, deterministic validation errors, hash-chained audit timeline, and InvoiceIQ explanations.
              </div>
            ) : (
              <div className="space-y-4 rounded-xl border border-slate-200 bg-white p-5 shadow-sm">
                <div className="flex items-start justify-between gap-2">
                  <div>
                    <h3 className="text-base font-bold text-slate-900">
                      {detailQ.data.invoice.invoiceNumber || detailQ.data.invoice.sourceTxnId}
                    </h3>
                    <p className="text-xs text-slate-500">Trace: <code>{detailQ.data.invoice.traceId}</code></p>
                  </div>
                  <StatusBadge status={detailQ.data.invoice.status} />
                </div>

                {session.role === "FINANCE" && (detailQ.data.invoice.status === "VALIDATION_FAILED" || detailQ.data.invoice.status === "ACCEPTED") && (
                  <div className="flex gap-2">
                    {detailQ.data.invoice.status === "VALIDATION_FAILED" && (
                      <button
                        type="button"
                        onClick={() => setDialog({ mode: "patch", fieldPath: "customer.tin", newValue: "" })}
                        className="rounded-md bg-indigo-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-700"
                      >
                        Correct &amp; Revalidate
                      </button>
                    )}
                    <button
                      type="button"
                      onClick={() => setDialog({ mode: "cancel" })}
                      className="rounded-md border border-rose-300 px-3 py-1.5 text-xs font-medium text-rose-700 hover:bg-rose-50"
                    >
                      Cancel Invoice
                    </button>
                  </div>
                )}

                {detailQ.data.errors.length > 0 && (
                  <div className="space-y-1.5">
                    <h4 className="text-xs font-semibold uppercase tracking-wide text-rose-700 flex items-center gap-1">
                      <ShieldAlert className="h-3.5 w-3.5" /> Deterministic Rule Errors ({detailQ.data.errors.length})
                    </h4>
                    {detailQ.data.errors.map((e) => (
                      <div key={e.id} className="rounded border border-rose-200 bg-rose-50/50 p-2 text-xs">
                        <span className="font-mono font-bold text-rose-800">{e.ruleCode}</span>{" "}
                        <span className="text-slate-600">({e.fieldPath})</span>: {e.message}
                      </div>
                    ))}
                  </div>
                )}

                {(detailQ.data.invoice.status === "VALIDATION_FAILED" || detailQ.data.invoice.status === "REJECTED") && (
                  <InvestigationPanel
                    investigation={investigation}
                    loading={iqLoading}
                    onRequest={triggerIQ}
                    onFeedback={async (fb) => {
                      if (!investigation) return;
                      await apiFetch(`/investigations/${investigation.id}/feedback`, session.accessToken, {
                        method: "POST",
                        body: JSON.stringify({ feedback: fb })
                      });
                      setInvestigation({ ...investigation, feedback: fb });
                    }}
                    onApplyPatch={(fp, nv) => setDialog({ mode: "patch", fieldPath: fp, newValue: nv })}
                  />
                )}

                {timelineQ.data && (
                  <div className="space-y-2 border-t border-slate-200 pt-3">
                    <div className="flex items-center justify-between">
                      <h4 className="text-xs font-semibold text-slate-700 flex items-center gap-1">
                        <FileCheck2 className="h-3.5 w-3.5 text-emerald-600" /> Audit Chain Timeline
                      </h4>
                      <span className={`inline-flex items-center gap-1 rounded px-2 py-0.5 text-[11px] font-semibold ${
                        timelineQ.data.chainVerification.valid ? "bg-emerald-100 text-emerald-800" : "bg-red-100 text-red-800"
                      }`}>
                        <CheckCircle2 className="h-3 w-3" />
                        {timelineQ.data.chainVerification.valid ? "Hash Chain Verified" : "Tampering Detected"}
                      </span>
                    </div>
                    <ul className="space-y-1.5 text-xs">
                      {timelineQ.data.events.map((ev) => (
                        <li key={ev.seq} className="rounded bg-slate-50 p-2 border border-slate-100">
                          <div className="flex justify-between font-medium">
                            <span>#{ev.seq} {ev.eventType}</span>
                            <span className="text-slate-500">{ev.actor}</span>
                          </div>
                          <div className="font-mono text-[10px] text-slate-400 truncate">hash: {ev.hash}</div>
                        </li>
                      ))}
                    </ul>
                  </div>
                )}
              </div>
            )}
          </div>
        </div>
      )}

      {tab === "patterns" && (
        <div className="rounded-xl border border-slate-200 bg-white p-5 shadow-sm space-y-3">
          <h3 className="text-base font-bold">Recurring Error Patterns (InvoiceIQ SQL Clustering)</h3>
          <div className="space-y-2">
            {(patternsQ.data?.items ?? []).map((p) => (
              <div key={p.id} className="flex items-center justify-between rounded-lg border border-slate-200 p-3 text-xs">
                <div>
                  <span className="font-mono font-bold text-rose-700">{p.ruleCode}</span>{" "}
                  <span className="text-slate-500">({p.stage} · {p.fieldPath})</span>
                  <div className="text-slate-600 mt-0.5">Occurrences: <strong>{p.occurrenceCount}</strong> · Status: {p.status}</div>
                </div>
              </div>
            ))}
            {(patternsQ.data?.items ?? []).length === 0 && (
              <p className="text-sm text-slate-500">No error patterns recorded yet.</p>
            )}
          </div>
        </div>
      )}

      {tab === "admin" && (
        <div className="rounded-xl border border-slate-200 bg-white p-5 shadow-sm space-y-3">
          <h3 className="text-base font-bold">Versioned Validation Rule Sets</h3>
          <div className="space-y-2">
            {(rulesQ.data?.items ?? []).map((rs) => (
              <div key={rs.version} className="flex items-center justify-between rounded border border-slate-200 p-3 text-xs">
                <div>
                  <strong className="font-mono">{rs.version}</strong> · Effective {rs.effectiveFrom}
                </div>
                <span className={`rounded px-2 py-0.5 font-semibold ${rs.status === "ACTIVE" ? "bg-emerald-100 text-emerald-800" : "bg-slate-100"}`}>
                  {rs.status}
                </span>
              </div>
            ))}
          </div>
        </div>
      )}

      <ReasonDialog
        open={!!dialog}
        title={dialog?.mode === "cancel" ? "Cancel Invoice" : "Correct Canonical Data & Revalidate"}
        auditConsequence="Every mutation creates an immutable, hash-chained audit event recording your user identity and reason."
        showPatchFields={dialog?.mode === "patch"}
        initialFieldPath={dialog?.fieldPath}
        initialNewValue={dialog?.newValue}
        onClose={() => setDialog(null)}
        onConfirm={handleConfirmDialog}
      />
    </div>
  );
}
