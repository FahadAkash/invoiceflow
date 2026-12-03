package auth_test

import (
	"testing"
	"time"

	"invoiceflow/internal/auth"
	"invoiceflow/internal/domain"
)

func TestRBACMatrixAndSREMaksing(t *testing.T) {
	if auth.HasCapability(auth.RoleSupport, auth.CapIngestCorrect) {
		t.Fatal("SUPPORT must not ingest or correct invoices")
	}
	if auth.HasCapability(auth.RoleFinance, auth.CapOpsReplay) {
		t.Fatal("FINANCE must not access ops replay")
	}
	if !auth.HasCapability(auth.RoleAuditor, auth.CapAuditVerify) {
		t.Fatal("AUDITOR must be able to verify audit chains")
	}
	if auth.HasCapability(auth.RoleAuditor, auth.CapRequestAI) {
		t.Fatal("AUDITOR must not request AI investigations")
	}

	tok, err := auth.IssueToken("sec", "iss", "sre@demo.local", auth.RoleSRE, []string{"ent-1"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	claims, err := auth.ParseToken("sec", tok)
	if err != nil || claims.Role != auth.RoleSRE {
		t.Fatalf("token roundtrip failed: %+v err=%v", claims, err)
	}

	inv := domain.Invoice{
		ID: "1",
		Canonical: &domain.CanonicalInvoice{
			Customer: domain.Party{ExternalID: "C102", Name: "Secret Name", TIN: "IG0000000001"},
		},
	}
	masked := auth.MaskInvoiceForRole(auth.RoleSRE, inv)
	if masked.Canonical.Customer.Name != "[REDACTED_PII]" || masked.Canonical.Customer.TIN != "[REDACTED_PII]" {
		t.Fatalf("expected SRE PII masking, got %+v", masked.Canonical.Customer)
	}
}
