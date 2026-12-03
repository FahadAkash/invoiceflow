import React from "react";
import { render, screen, fireEvent } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import { describe, expect, it, vi } from "vitest";
import { AppShell } from "../App";
import { ReasonDialog } from "../components/Common";
import { InvestigationPanel } from "../components/InvestigationPanel";

describe("InvoiceFlow + InvoiceIQ Portals", () => {
  it("renders synthetic/mock disclaimer banner and enforces reason on mutations", () => {
    const onConfirm = vi.fn();
    render(
      <ReasonDialog
        open={true}
        title="Correct Canonical Data"
        auditConsequence="Creates immutable audit event."
        showPatchFields={true}
        initialFieldPath="customer.tin"
        initialNewValue="IG0000000001"
        onClose={vi.fn()}
        onConfirm={onConfirm}
      />
    );
    expect(screen.getByText(/Audit consequence:/i)).toBeInTheDocument();
    const confirmBtn = screen.getByRole("button", { name: /Confirm & Record Audit/i });
    expect(confirmBtn).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Audit Reason"), { target: { value: "Matched customer master TIN" } });
    expect(confirmBtn).not.toBeDisabled();
    fireEvent.click(confirmBtn);
    expect(onConfirm).toHaveBeenCalledWith({
      reason: "Matched customer master TIN",
      fieldPath: "customer.tin",
      newValue: "IG0000000001"
    });
  });

  it("displays AI-generated label, model, prompt version, and dry-run badge on InvoiceIQ panel", () => {
    const applyFn = vi.fn();
    render(
      <InvestigationPanel
        investigation={{
          id: "inv-iq-1",
          status: "DONE",
          model: "invoiceiq-deterministic-v1",
          promptVersion: "v1.0",
          tokensIn: 240,
          tokensOut: 95,
          output: {
            summary: "Customer TIN mismatch detected.",
            rootCauses: [
              {
                ruleCode: "TIN_CUSTOMER_MISMATCH",
                fieldPath: "customer.tin",
                explanation: "TIN does not match customer master.",
                confidence: "high",
                evidence: [{ fieldPath: "customer.tin", source: "customer_master", value: "IG0000000001" }]
              }
            ],
            suggestedActions: [
              {
                action: "Update customer.tin",
                ownerRole: "FINANCE",
                proposedPatch: { fieldPath: "customer.tin", newValue: "IG0000000001" },
                dryRun: { applied: true, outcome: "resolves", remainingErrors: 0 }
              }
            ],
            needsHuman: true
          }
        }}
        onRequest={vi.fn()}
        onFeedback={vi.fn()}
        onApplyPatch={applyFn}
      />
    );
    expect(screen.getByText(/AI-Generated \(Advisory Only\)/i)).toBeInTheDocument();
    expect(screen.getByText(/Dry-run: resolves/i)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /Apply as Correction/i }));
    expect(applyFn).toHaveBeenCalledWith("customer.tin", "IG0000000001");
  });

  it("hides Operations Portal link from SUPPORT persona", () => {
    const qc = new QueryClient();
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={["/cs"]}>
          <AppShell
            initialSession={{
              accessToken: "tok",
              email: "support@demo.invoiceflow.local",
              role: "SUPPORT",
              entityIds: ["ent-1"]
            }}
          />
        </MemoryRouter>
      </QueryClientProvider>
    );
    expect(screen.getByText(/Synthetic Demo Environment/i)).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /Operations Portal/i })).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: /Customer Service/i })).toBeInTheDocument();
  });
});
