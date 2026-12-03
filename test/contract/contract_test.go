package contract_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"

	"invoiceflow/internal/domain"
	"invoiceflow/internal/lhdn"
	"invoiceflow/internal/mocklhdn"
	"invoiceflow/internal/rules"
	"invoiceflow/internal/ubl"
)

func TestUBLMatchesMyInvoisContractFixture(t *testing.T) {
	rawFix, err := os.ReadFile("fixtures/myinvois_ubl_contract.json")
	if err != nil {
		t.Fatal(err)
	}
	var fix struct {
		ExpectedTopKeys     []string `json:"expectedTopKeys"`
		ExpectedInvoiceKeys []string `json:"expectedInvoiceKeys"`
	}
	if err := json.Unmarshal(rawFix, &fix); err != nil {
		t.Fatal(err)
	}

	built, err := ubl.Build(domain.CanonicalInvoice{
		DocumentType:  domain.DocTypeInvoice,
		InvoiceNumber: "INV-CONTRACT-1",
		IssueDate:     "2026-12-02",
		Currency:      "MYR",
		Supplier:      domain.Party{TIN: "C0000000001", Name: "Demo Telco"},
		Customer:      domain.Party{TIN: "IG0000000001", Name: "Demo Cust"},
		Lines: []domain.LineItem{
			{LineNo: 1, Description: "Data", Quantity: "1", UnitPrice: "50.00", TaxCategory: "SST", TaxRate: "6.00", TaxAmount: "3.00", LineTotal: "53.00"},
		},
		Totals: domain.Totals{Net: "50.00", Tax: "3.00", Gross: "53.00"},
	})
	if err != nil {
		t.Fatal(err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(built.JSONBytes, &parsed); err != nil {
		t.Fatal(err)
	}
	for _, k := range fix.ExpectedTopKeys {
		if _, ok := parsed[k]; !ok {
			t.Fatalf("missing top-level UBL contract key %q", k)
		}
	}
	invArr := parsed["Invoice"].([]any)
	invObj := invArr[0].(map[string]any)
	for _, k := range fix.ExpectedInvoiceKeys {
		if _, ok := invObj[k]; !ok {
			t.Fatalf("missing invoice-level UBL contract key %q", k)
		}
	}
}

func TestMockLHDNContractAndUnknownErrorDriftAlert(t *testing.T) {
	mock := mocklhdn.NewServer()
	ts := httptest.NewServer(mock.Echo())
	defer ts.Close()

	cli := lhdn.NewHTTPClient(ts.URL, "demo", "secret", nil)
	ctx := context.Background()
	tok, ttl, err := cli.Authenticate(ctx)
	if err != nil || tok == "" || ttl <= 0 {
		t.Fatalf("auth contract failed: tok=%q ttl=%v err=%v", tok, ttl, err)
	}

	// Trigger FR-33 unknown error code contract check
	mock.SetFaults(mocklhdn.FaultConfig{ForceUnknownCode: true, RateLimitPerMin: 1000, TokenTTLSeconds: 3600})
	built, _ := ubl.Build(domain.CanonicalInvoice{
		DocumentType: domain.DocTypeInvoice, InvoiceNumber: "INV-UNK-1", IssueDate: "2026-12-02", Currency: "MYR",
		Supplier: domain.Party{TIN: "C1", Name: "S"}, Customer: domain.Party{TIN: "IG1", Name: "C"},
		Lines:  []domain.LineItem{{LineNo: 1, Description: "Plan", Quantity: "1", UnitPrice: "10.00", TaxCategory: "SST", TaxRate: "6.00", TaxAmount: "0.60", LineTotal: "10.60"}},
		Totals: domain.Totals{Net: "10.00", Tax: "0.60", Gross: "10.60"},
	})
	resp, err := cli.Submit(ctx, tok, lhdn.SubmitRequest{
		Documents: []lhdn.SubmitDocument{lhdn.EncodeDocument("JSON", built.JSONBytes, built.SHA256, "INV-UNK-1", "inv-1")},
	})
	if err != nil || resp.SubmissionUID == "" {
		t.Fatalf("submit contract failed: %+v err=%v", resp, err)
	}
	st, err := cli.GetSubmission(ctx, tok, resp.SubmissionUID)
	if err != nil || len(st.DocumentSummary) != 1 || st.DocumentSummary[0].Status != "Invalid" {
		t.Fatalf("status contract failed: %+v err=%v", st, err)
	}
	mapped, isUnknown := rules.ClassifyLHDNCode(st.DocumentSummary[0].ValidationErrors[0].Code)
	if !isUnknown || mapped != rules.ErrLHDNUnknown {
		t.Fatalf("expected FR-33 unknown code classification, got mapped=%s unknown=%v", mapped, isUnknown)
	}
}
