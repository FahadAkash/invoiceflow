package rules_test

import (
	"context"
	"testing"
	"time"

	"invoiceflow/internal/domain"
	"invoiceflow/internal/rules"
	"invoiceflow/internal/store/memory"
)

func baseValidInvoice(now time.Time) domain.CanonicalInvoice {
	return domain.CanonicalInvoice{
		DocumentType:  domain.DocTypeInvoice,
		InvoiceNumber: "INV-2026-90001",
		IssueDate:     now.Format("2006-01-02"),
		Currency:      "MYR",
		Supplier:      domain.Party{TIN: "C0000000001", Name: "Demo Telco Sdn Bhd"},
		Customer:      domain.Party{ExternalID: "C102", TIN: "IG0000000001", Name: "Demo Customer Sdn Bhd"},
		Lines: []domain.LineItem{
			{
				LineNo: 1, Description: "Postpaid plan", Quantity: "1", UnitPrice: "1000.00",
				TaxCategory: "SST", TaxRate: "6.00", TaxAmount: "60.00", LineTotal: "1060.00",
			},
		},
		Totals: domain.Totals{Net: "1000.00", Tax: "60.00", Gross: "1060.00"},
	}
}

func TestEngineEvaluatesAllRulesAndFixturesGate(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewStore()
	rs, err := repo.GetActiveRuleSet(ctx)
	if err != nil {
		t.Fatal(err)
	}
	def, err := rules.ParseDefinition(rs.Definition)
	if err != nil {
		t.Fatal(err)
	}
	fixedNow := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	eng := &rules.Engine{Now: func() time.Time { return fixedNow }}

	good := baseValidInvoice(fixedNow)
	if errs := eng.Evaluate(ctx, def, memory.DemoEntityID, "inv-1", good, repo); len(errs) != 0 {
		t.Fatalf("expected 0 errors on valid invoice, got %+v", errs)
	}

	// Multi-defect invoice: must NOT short-circuit!
	bad := good
	bad.Customer.TIN = "BADTIN"
	bad.Currency = "EUR"
	bad.Totals.Gross = "999.00"
	errs := eng.Evaluate(ctx, def, memory.DemoEntityID, "inv-2", bad, repo)
	if len(errs) < 3 {
		t.Fatalf("expected at least 3 errors without short-circuiting, got %+v", errs)
	}

	// Verify activation fixture gate rejects incomplete fixture set (Chaos C9)
	if err := eng.ValidateActivationFixtures(ctx, def, memory.DemoEntityID, nil, repo); err == nil {
		t.Fatal("expected activation gate to reject missing fixtures")
	}
}
