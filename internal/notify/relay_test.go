package notify_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"invoiceflow/internal/notify"
	"invoiceflow/internal/store"
	"invoiceflow/internal/store/memory"
)

func TestWebhookSignVerifyAndOutboxDrain(t *testing.T) {
	secret := "top-secret-hmac"
	body := []byte(`{"eventId":"evt_1","type":"invoice.accepted"}`)
	now := time.Unix(1733100000, 0).UTC()
	sig := notify.SignPayload(secret, now.Unix(), body)

	if !notify.VerifySignature(secret, "1733100000", sig, body, now.Add(time.Minute), 5*time.Minute) {
		t.Fatal("expected valid HMAC signature within 5-minute tolerance")
	}
	if notify.VerifySignature(secret, "1733100000", sig, body, now.Add(10*time.Minute), 5*time.Minute) {
		t.Fatal("expected expired timestamp outside tolerance to be rejected")
	}
	if notify.VerifySignature(secret, "1733100000", sig, []byte(`tampered`), now, 5*time.Minute) {
		t.Fatal("expected tampered body to fail signature check")
	}

	// Simulate Chaos C8: webhook receiver down then recovers
	var down atomic.Bool
	down.Store(true)
	var receivedCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		receivedCount.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	repo := memory.NewStore()
	ctx := context.Background()
	_, _ = repo.SaveWebhookEndpoint(ctx, store.WebhookEndpoint{
		ID: "a1000000-0000-4000-8000-000000000001", EntityID: memory.DemoEntityID,
		URL: srv.URL, SecretRef: "env:SAP_WEBHOOK_SECRET", Active: true,
	})
	res, _ := repo.InsertInvoice(ctx, store.NewInvoice{
		EntityID: memory.DemoEntityID, SourceSystem: "SAP", SourceTxnID: "T-WH-1",
		DocumentType: "INVOICE", RawObjectKey: "raw/1", RawHash: "h1",
	})
	_ = repo.Transition(ctx, store.TransitionParams{InvoiceID: res.ID, From: "RECEIVED", To: "TRANSFORMED", Actor: "w", EventType: "T"})
	_ = repo.Transition(ctx, store.TransitionParams{InvoiceID: res.ID, From: "TRANSFORMED", To: "VALIDATED", Actor: "w", EventType: "V"})
	_ = repo.Transition(ctx, store.TransitionParams{InvoiceID: res.ID, From: "VALIDATED", To: "READY_TO_SUBMIT", Actor: "w", EventType: "B"})
	sub, _, _ := repo.ClaimReadyToSubmit(ctx, memory.DemoEntityID, 10, 100000, "b")
	_ = repo.ApplySubmitSuccess(ctx, *sub, "UID-1", []string{res.ID}, nil, "s")
	_, _ = repo.ApplyPollResults(ctx, *sub, []store.PollItemUpdate{{
		InvoiceID: res.ID, Accepted: true, LHDNDocumentUUID: "UUID-1", LHDNLongID: "LONG-1",
	}}, "p")

	nowClock := time.Now().UTC()
	relay := notify.NewRelay(repo, secret, 72*time.Hour, nil)
	relay.Now = func() time.Time { return nowClock }

	// Outage: delivery fails and stays PENDING
	delivered, err := relay.FlushDue(ctx, 10)
	if err != nil || delivered != 0 {
		t.Fatalf("expected 0 delivered during outage, got %d err=%v", delivered, err)
	}

	// Receiver recovers and clock passes retry backoff
	down.Store(false)
	nowClock = nowClock.Add(5 * time.Second)
	delivered, err = relay.FlushDue(ctx, 10)
	if err != nil || delivered != 1 || receivedCount.Load() != 1 {
		t.Fatalf("expected 1 delivered after recovery, got delivered=%d received=%d err=%v", delivered, receivedCount.Load(), err)
	}
}
