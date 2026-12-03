import React, { useState } from "react";
import { FileDown, Search } from "lucide-react";
import { apiFetch, type Invoice, type Session } from "../api/client";
import { StatusBadge } from "../components/Common";

export function CustomerServicePortal({ session }: { session: Session }) {
  const [customerId, setCustomerId] = useState("C102");
  const [items, setItems] = useState<Invoice[]>([]);
  const [selectedPdfId, setSelectedPdfId] = useState<string | null>(null);
  const [searched, setSearched] = useState(false);

  const handleSearch = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!customerId.trim()) return;
    const res = await apiFetch<{ items: Invoice[] }>(`/customers/${encodeURIComponent(customerId.trim())}/invoices`, session.accessToken);
    setItems(res.items || []);
    setSearched(true);
  };

  return (
    <div className="space-y-6">
      <form onSubmit={handleSearch} className="flex flex-wrap gap-3 rounded-xl border border-slate-200 bg-white p-4 shadow-sm">
        <input
          aria-label="Customer External ID or UUID"
          value={customerId}
          onChange={(e) => setCustomerId(e.target.value)}
          placeholder="Customer ID (e.g. C102)"
          className="flex-1 min-w-[240px] rounded-md border border-slate-300 px-3 py-1.5 text-sm"
        />
        <button
          type="submit"
          className="inline-flex items-center gap-1.5 rounded-md bg-indigo-600 px-4 py-1.5 text-sm font-medium text-white hover:bg-indigo-700"
        >
          <Search className="h-4 w-4" /> Lookup Customer Invoices
        </button>
      </form>

      <div className="grid gap-6 lg:grid-cols-12">
        <div className="lg:col-span-6 space-y-2">
          {items.map((inv) => (
            <div key={inv.id} className="flex items-center justify-between rounded-xl border border-slate-200 bg-white p-4 shadow-sm">
              <div>
                <div className="font-semibold text-sm text-slate-900">{inv.invoiceNumber || inv.sourceTxnId}</div>
                <div className="text-xs text-slate-500 mt-0.5">LHDN UUID: {inv.lhdnDocumentUuid || "Pending"}</div>
                <div className="mt-1.5"><StatusBadge status={inv.status} /></div>
              </div>
              <div className="flex gap-2">
                {inv.pdfStatus === "DONE" ? (
                  <>
                    <button
                      type="button"
                      onClick={() => setSelectedPdfId(inv.id)}
                      className="rounded-md border border-indigo-600 px-3 py-1.5 text-xs font-medium text-indigo-700 hover:bg-indigo-50"
                    >
                      Preview PDF
                    </button>
                    <a
                      href={`/api/v1/invoices/${inv.id}/pdf?token=${encodeURIComponent(session.accessToken)}`}
                      className="inline-flex items-center gap-1 rounded-md bg-indigo-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-700"
                    >
                      <FileDown className="h-3.5 w-3.5" /> Download
                    </a>
                  </>
                ) : (
                  <span className="text-xs text-slate-400">PDF: {inv.pdfStatus}</span>
                )}
              </div>
            </div>
          ))}
          {searched && items.length === 0 && (
            <p className="text-sm text-slate-500">No historical invoices found for customer {customerId}.</p>
          )}
        </div>

        <div className="lg:col-span-6">
          {selectedPdfId ? (
            <iframe
              title="Invoice PDF Preview"
              src={`/api/v1/invoices/${selectedPdfId}/pdf?token=${encodeURIComponent(session.accessToken)}`}
              className="h-[540px] w-full rounded-xl border border-slate-200 bg-white"
            />
          ) : (
            <div className="rounded-xl border border-dashed border-slate-300 bg-white p-10 text-center text-sm text-slate-500">
              Select an accepted invoice with completed PDF generation to preview or download.
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
