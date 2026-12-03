package ubl_test

import (
	"bytes"
	"testing"

	"invoiceflow/internal/domain"
	"invoiceflow/internal/ubl"
)

func TestBuildDeterminism(t *testing.T) {
	c := domain.CanonicalInvoice{
		DocumentType:  domain.DocTypeInvoice,
		InvoiceNumber: "INV-2026-000123",
		IssueDate:     "2026-12-01",
		Currency:      "MYR",
		Supplier:      domain.Party{TIN: "C0000000001", Name: "Demo Telco Sdn Bhd"},
		Customer:      domain.Party{ExternalID: "C102", TIN: "IG0000000001", Name: "Demo Customer"},
		Lines: []domain.LineItem{
			{LineNo: 1, Description: "Postpaid plan", Quantity: "1", UnitPrice: "1000.00", TaxCategory: "SST", TaxRate: "6.00", TaxAmount: "60.00", LineTotal: "1060.00"},
		},
		Totals: domain.Totals{Net: "1000.00", Tax: "60.00", Gross: "1060.00"},
	}

	out1, err := ubl.Build(c)
	if err != nil {
		t.Fatal(err)
	}
	out2, err := ubl.Build(c)
	if err != nil {
		t.Fatal(err)
	}
	if out1.SHA256 != out2.SHA256 || !bytes.Equal(out1.JSONBytes, out2.JSONBytes) || !bytes.Equal(out1.XMLBytes, out2.XMLBytes) {
		t.Fatal("UBL build is not deterministic across runs")
	}
	if !bytes.Contains(out1.XMLBytes, []byte("INV-2026-000123")) {
		t.Fatal("XML output missing invoice number")
	}
}
