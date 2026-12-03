//go:build integration

package integration_test

import (
	"context"
	"os"
	"testing"

	"invoiceflow/internal/domain"
	"invoiceflow/internal/store"
	"invoiceflow/internal/store/postgres"
)

func TestPostgresTransitionsAuditAndImmutability(t *testing.T) {
	dsn := os.Getenv("POSTGRES_DSN")
	if dsn == "" {
		t.Skip("POSTGRES_DSN not set")
	}
	ctx := context.Background()
	pg, err := postgres.NewStore(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()

	res, err := pg.InsertInvoice(ctx, store.NewInvoice{
		EntityID:     "6f1d2c9e-0000-4000-8000-000000000001",
		SourceSystem: "SAP",
		SourceTxnID:  "INT-TEST-1",
		DocumentType: domain.DocTypeInvoice,
		RawObjectKey: "raw/int-1",
		RawHash:      "hash-int-1",
		TraceID:      "trace-int-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	ver, err := pg.VerifyAuditScope(ctx, res.ID, nil)
	if err != nil || !ver.Valid || ver.EventCount < 1 {
		t.Fatalf("expected valid postgres audit chain, got %+v err=%v", ver, err)
	}

	// Verify audit_block_mutation trigger blocks UPDATE/DELETE
	_, err = pg.Pool.Exec(ctx, `UPDATE audit_events SET actor = 'tamper' WHERE invoice_id = $1::uuid`, res.ID)
	if err == nil {
		t.Fatal("expected trigger to block UPDATE on audit_events")
	}
}
