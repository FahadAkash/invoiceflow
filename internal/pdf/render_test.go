package pdf_test

import (
	"bytes"
	"context"
	"testing"

	"invoiceflow/internal/domain"
	"invoiceflow/internal/pdf"
	"invoiceflow/internal/store"
	"invoiceflow/internal/store/memory"
	"invoiceflow/internal/store/objectstore"
)

func TestPDFRenderAndWorkerIdempotency(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewStore()
	objs := objectstore.NewMemoryStore()

	res, _ := repo.InsertInvoice(ctx, store.NewInvoice{
		EntityID: memory.DemoEntityID, SourceSystem: "SAP", SourceTxnID: "TXN-PDF-1",
		DocumentType: domain.DocTypeInvoice, RawObjectKey: "raw/1", RawHash: "h1",
	})
	canon := domain.CanonicalInvoice{
		DocumentType: domain.DocTypeInvoice, InvoiceNumber: "INV-PDF-1", IssueDate: "2026-12-01", Currency: "MYR",
		Supplier: domain.Party{TIN: "C0000000001", Name: "Demo Telco Sdn Bhd"},
		Customer: domain.Party{ExternalID: "C102", TIN: "IG0000000001", Name: "Demo Customer"},
		Lines:    []domain.LineItem{{LineNo: 1, Description: "5G Plan", Quantity: "1", UnitPrice: "100.00", TaxCategory: "SST", TaxRate: "6.00", TaxAmount: "6.00", LineTotal: "106.00"}},
		Totals:   domain.Totals{Net: "100.00", Tax: "6.00", Gross: "106.00"},
	}
	_ = repo.Transition(ctx, store.TransitionParams{InvoiceID: res.ID, From: domain.StatusReceived, To: domain.StatusTransformed, Actor: "w", EventType: "T", Canonical: &canon})
	_ = repo.Transition(ctx, store.TransitionParams{InvoiceID: res.ID, From: domain.StatusTransformed, To: domain.StatusValidated, Actor: "w", EventType: "V"})
	_ = repo.Transition(ctx, store.TransitionParams{InvoiceID: res.ID, From: domain.StatusValidated, To: domain.StatusReadyToSubmit, Actor: "w", EventType: "B", UBLHash: "ublhash123"})
	sub, _, _ := repo.ClaimReadyToSubmit(ctx, memory.DemoEntityID, 10, 100000, "b")
	_ = repo.ApplySubmitSuccess(ctx, *sub, "UID-1", []string{res.ID}, nil, "s")
	_, _ = repo.ApplyPollResults(ctx, *sub, []store.PollItemUpdate{{
		InvoiceID: res.ID, Accepted: true, LHDNDocumentUUID: "doc-uuid-1", LHDNLongID: "long-id-1",
	}}, "p")

	h := &pdf.Handler{Repo: repo, Objects: objs}
	if err := h.HandleInvoice(ctx, res.ID); err != nil {
		t.Fatal(err)
	}
	// Second run is an idempotent no-op
	if err := h.HandleInvoice(ctx, res.ID); err != nil {
		t.Fatal(err)
	}

	inv, err := repo.GetInvoice(ctx, res.ID, nil)
	if err != nil || inv.PDFStatus != "DONE" || inv.PDFObjectKey == "" {
		t.Fatalf("expected DONE PDF, got status=%s key=%s", inv.PDFStatus, inv.PDFObjectKey)
	}
	b, err := objs.Get(ctx, inv.PDFObjectKey)
	if err != nil || !bytes.HasPrefix(b, []byte("%PDF")) {
		t.Fatalf("expected valid PDF header bytes, got len=%d err=%v", len(b), err)
	}
}
