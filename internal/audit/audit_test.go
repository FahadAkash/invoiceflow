package audit

import (
	"testing"
	"time"
)

func TestVerifyChainValidAndTampered(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 123456, time.UTC)
	e1 := Event{
		EntityID: "ent-1", InvoiceID: "inv-1", Seq: 1,
		EventType: "INGESTED", To: "RECEIVED", Actor: "system:SAP",
		Payload: map[string]any{"batchRef": "B1"}, PrevHash: GenesisPrevHash, CreatedAt: now,
	}
	h1, err := ComputeHash(GenesisPrevHash, e1)
	if err != nil {
		t.Fatal(err)
	}
	e1.Hash = h1

	e2 := Event{
		EntityID: "ent-1", InvoiceID: "inv-1", Seq: 2,
		EventType: "TRANSFORMED", From: "RECEIVED", To: "TRANSFORMED", Actor: "worker:transform",
		Payload: map[string]any{"mapping": "sap-v3"}, PrevHash: h1, CreatedAt: now.Add(time.Second),
	}
	h2, err := ComputeHash(h1, e2)
	if err != nil {
		t.Fatal(err)
	}
	e2.Hash = h2

	res := VerifyChain([]Event{e1, e2})
	if !res.Valid || res.EventCount != 2 || res.RootHash != h2 {
		t.Fatalf("expected valid chain, got %+v", res)
	}

	// Simulate Chaos C11: tamper with payload on row 1 without updating hashes
	tampered := e1
	tampered.Payload = map[string]any{"batchRef": "TAMPERED"}
	resBad := VerifyChain([]Event{tampered, e2})
	if resBad.Valid || len(resBad.Failures) == 0 {
		t.Fatalf("expected tampered chain detection, got %+v", resBad)
	}
}
