package golden_test

import (
	"context"
	"testing"

	"invoiceflow/internal/iq"
	"invoiceflow/test/golden"
)

func TestInvoiceIQ220GoldenAndAdversarialEval(t *testing.T) {
	rep, err := golden.RunEval(context.Background(), iq.NewMockProvider("invoiceiq-deterministic-v1"), "invoiceiq-deterministic-v1")
	if err != nil {
		t.Fatal(err)
	}
	if rep.TotalCases < 200 {
		t.Fatalf("expected >=200 golden cases, got %d", rep.TotalCases)
	}
	if !rep.PassedAllTargets {
		t.Fatalf("eval targets failed: %+v", rep)
	}
}
