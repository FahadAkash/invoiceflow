package chaos_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"invoiceflow/internal/domain"
	"invoiceflow/internal/ingest"
	"invoiceflow/internal/lhdn"
	"invoiceflow/internal/mocklhdn"
	"invoiceflow/internal/notify"
	"invoiceflow/internal/obs"
	"invoiceflow/internal/pdf"
	"invoiceflow/internal/poll"
	"invoiceflow/internal/queue"
	"invoiceflow/internal/reconcile"
	"invoiceflow/internal/rules"
	"invoiceflow/internal/store"
	"invoiceflow/internal/store/memory"
	"invoiceflow/internal/store/objectstore"
	"invoiceflow/internal/submit"
	"invoiceflow/internal/transform"
	"invoiceflow/internal/ubl"
	"github.com/prometheus/client_golang/prometheus"
)

type harness struct {
	repo    *memory.Store
	objs    *objectstore.MemoryStore
	q       *queue.MemoryEnqueuer
	mock    *mocklhdn.Server
	ts      *httptest.Server
	ing     *ingest.Service
	transH  *transform.Handler
	ruleH   *rules.Handler
	ublH    *ubl.Handler
	batcher *submit.Batcher
	subH    *submit.Handler
	pollH   *poll.Handler
	pdfH    *pdf.Handler
	sweeper *reconcile.Sweeper
	cb      *lhdn.DefaultCircuitBreaker
	metrics *obs.Metrics
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	reg := prometheus.NewRegistry()
	m := obs.NewMetrics(reg)
	repo := memory.NewStore()
	objs := objectstore.NewMemoryStore()
	q := queue.NewMemoryEnqueuer()
	mock := mocklhdn.NewServer()
	ts := httptest.NewServer(mock.Echo())
	t.Cleanup(ts.Close)

	mapper, err := transform.NewDefaultMapper()
	if err != nil {
		t.Fatal(err)
	}
	cli := lhdn.NewHTTPClient(ts.URL, "demo", "secret", m)
	tokSrc := lhdn.NewTokenSource(cli, nil, 5*time.Minute)
	limiter := lhdn.NewRateLimiter(nil, 1000, m)
	cb := lhdn.NewCircuitBreaker(lhdn.BreakerConfig{ConsecutiveFailures: 3, OpenMin: 2 * time.Second, OpenMax: 10 * time.Second}, m)
	ruleH := &rules.Handler{Repo: repo, Engine: rules.NewEngine(), Queue: q, Metrics: m}

	return &harness{
		repo:    repo,
		objs:    objs,
		q:       q,
		mock:    mock,
		ts:      ts,
		metrics: m,
		cb:      cb,
		ing:     &ingest.Service{Repo: repo, Objects: objs, Queue: q, Metrics: m, MaxBatch: 1000},
		transH:  &transform.Handler{Repo: repo, Objects: objs, Mapper: mapper, Queue: q, Metrics: m},
		ruleH:   ruleH,
		ublH:    &ubl.Handler{Repo: repo, Objects: objs, Metrics: m},
		batcher: &submit.Batcher{Repo: repo, Queue: q, MaxDocs: 50, MaxBytes: 2 * 1024 * 1024},
		subH:    &submit.Handler{Repo: repo, Objects: objs, LHDN: cli, Circuit: cb, Limiter: limiter, Auth: tokSrc, Queue: q, Rules: ruleH, Metrics: m, SafetyWindow: time.Millisecond},
		pollH:   &poll.Handler{Repo: repo, LHDN: cli, Auth: tokSrc, Queue: q, Metrics: m},
		pdfH:    &pdf.Handler{Repo: repo, Objects: objs},
		sweeper: &reconcile.Sweeper{Repo: repo, Queue: q, Metrics: m, StuckThreshold: time.Minute, SendingTimeout: time.Minute, PDFStuckAge: time.Minute},
	}
}

func (h *harness) ingestOne(t *testing.T, txn, invNo, tin string) string {
	t.Helper()
	today := time.Now().UTC().Format("20060102")
	p, _ := json.Marshal(map[string]any{
		"billDocNo": invNo, "custId": "C102", "custTin": tin,
		"postingDate": today, "curr": "MYR",
		"items": []map[string]any{{"text": "Plan", "qty": 1, "price": "100.00", "taxCode": "SST6"}},
	})
	req := ingest.BatchRequest{
		EntityID: memory.DemoEntityID, SourceSystem: "SAP", BatchRef: "B-" + txn,
		DocumentType: domain.DocTypeInvoice, Records: []ingest.BatchRecord{{TxnID: txn, Payload: p}},
	}
	raw, _ := json.Marshal(req)
	_, resp, err := h.ing.IngestBatch(context.Background(), "", raw, req)
	if err != nil {
		t.Fatal(err)
	}
	return resp.Records[0].InvoiceID
}

func TestChaosC1WorkerCrashRedeliveryAndDuplicateSafety(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	id := h.ingestOne(t, "C1-TXN", "INV-C1", "IG0000000001")

	// Simulate worker crashes re-running handlers repeatedly
	for i := 0; i < 3; i++ {
		if err := h.transH.HandleInvoice(ctx, id); err != nil {
			t.Fatal(err)
		}
		if err := h.ruleH.HandleInvoice(ctx, id); err != nil {
			t.Fatal(err)
		}
		if err := h.ublH.HandleInvoice(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	subID, _ := h.batcher.RunEntity(ctx, memory.DemoEntityID)
	// Second concurrent batcher yields nothing
	if subID2, _ := h.batcher.RunEntity(ctx, memory.DemoEntityID); subID2 != "" {
		t.Fatalf("expected second batcher call to claim nothing, got %s", subID2)
	}
	// Duplicate submit delivery
	if err := h.subH.HandleSend(ctx, subID); err != nil {
		t.Fatal(err)
	}
	if err := h.subH.HandleSend(ctx, subID); err != nil {
		t.Fatal(err)
	}
	if h.mock.SubmissionCount() != 1 {
		t.Fatalf("expected exactly 1 submission at LHDN, got %d", h.mock.SubmissionCount())
	}
}

func TestChaosC2OutageCircuitOpensThenDrains(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	now := time.Now().UTC()
	h.cb.Now = func() time.Time { return now }

	// Trip circuit during LHDN outage across 3 consecutive submissions
	h.mock.SetFaults(mocklhdn.FaultConfig{OutageUntilUnix: time.Now().Add(time.Minute).Unix()})
	var subIDs []string
	var invIDs []string
	for i := 0; i < 3; i++ {
		sfx := string(rune('A' + i))
		id := h.ingestOne(t, "C2-TXN-"+sfx, "INV-C2-"+sfx, "IG0000000001")
		_ = h.transH.HandleInvoice(ctx, id)
		_ = h.ruleH.HandleInvoice(ctx, id)
		_ = h.ublH.HandleInvoice(ctx, id)
		subID, _ := h.batcher.RunEntity(ctx, memory.DemoEntityID)
		_ = h.subH.HandleSend(ctx, subID)
		subIDs = append(subIDs, subID)
		invIDs = append(invIDs, id)
	}
	if h.cb.State(ctx, memory.DemoEntityID) != lhdn.CircuitOpen {
		t.Fatalf("expected circuit OPEN after 3 consecutive outage errors, got %d", h.cb.State(ctx, memory.DemoEntityID))
	}

	// 4th invoice waits cleanly in READY_TO_SUBMIT/PREPARED while circuit is open
	idWait := h.ingestOne(t, "C2-TXN-WAIT", "INV-C2-WAIT", "IG0000000001")
	_ = h.transH.HandleInvoice(ctx, idWait)
	_ = h.ruleH.HandleInvoice(ctx, idWait)
	_ = h.ublH.HandleInvoice(ctx, idWait)
	subWait, _ := h.batcher.RunEntity(ctx, memory.DemoEntityID)
	_ = h.subH.HandleSend(ctx, subWait)
	subWaitRow, _, _ := h.repo.GetSubmission(ctx, subWait)
	if subWaitRow.Status != "PREPARED" {
		t.Fatalf("expected submission while circuit OPEN to stay PREPARED, got %s", subWaitRow.Status)
	}

	// Recover LHDN and advance clock past open window -> half-open probe succeeds and backlog drains
	h.mock.SetFaults(mocklhdn.FaultConfig{OutageUntilUnix: 0})
	now = now.Add(5 * time.Second)
	time.Sleep(5 * time.Millisecond)
	for _, sID := range append(subIDs, subWait) {
		if err := h.subH.HandleSend(ctx, sID); err != nil {
			t.Fatal(err)
		}
		// If submission was UNKNOWN during outage, reconcile reverted it to PREPARED; send once more
		cur, _, _ := h.repo.GetSubmission(ctx, sID)
		if cur.Status == "PREPARED" {
			if err := h.subH.HandleSend(ctx, sID); err != nil {
				t.Fatal(err)
			}
		}
		_ = h.pollH.HandlePoll(ctx, sID, 1)
	}
	for _, invID := range append(invIDs, idWait) {
		inv, _ := h.repo.GetInvoice(ctx, invID, nil)
		if inv.Status != domain.StatusAccepted {
			t.Fatalf("expected ACCEPTED for %s after recovery, got %s", invID, inv.Status)
		}
	}
	if h.cb.State(ctx, memory.DemoEntityID) != lhdn.CircuitClosed {
		t.Fatalf("expected circuit CLOSED after recovery, got %d", h.cb.State(ctx, memory.DemoEntityID))
	}
}

func TestChaosC3AmbiguousDropReconcilesWithoutDoubleSend(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.mock.SetFaults(mocklhdn.FaultConfig{AmbiguousDropNext: 1})

	id := h.ingestOne(t, "C3-TXN", "INV-C3", "IG0000000001")
	_ = h.transH.HandleInvoice(ctx, id)
	_ = h.ruleH.HandleInvoice(ctx, id)
	_ = h.ublH.HandleInvoice(ctx, id)
	subID, _ := h.batcher.RunEntity(ctx, memory.DemoEntityID)

	// Send processes on LHDN, then TCP drops -> submission becomes UNKNOWN
	_ = h.subH.HandleSend(ctx, subID)
	sub, _, _ := h.repo.GetSubmission(ctx, subID)
	if sub.Status != "UNKNOWN" {
		t.Fatalf("expected UNKNOWN submission on ambiguous drop, got %s", sub.Status)
	}

	// Reconcile adopts existing LHDN submission without creating a second one!
	if err := h.subH.HandleSend(ctx, subID); err != nil {
		t.Fatal(err)
	}
	if h.mock.SubmissionCount() != 1 {
		t.Fatalf("expected exactly 1 submission at LHDN after reconciliation, got %d", h.mock.SubmissionCount())
	}
	_ = h.pollH.HandlePoll(ctx, subID, 1)
	inv, _ := h.repo.GetInvoice(ctx, id, nil)
	if inv.Status != domain.StatusAccepted {
		t.Fatalf("expected ACCEPTED after reconciled poll, got %s", inv.Status)
	}
}

func TestChaosC4RedisFlushRecoveredByReconcilerSweeps(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	id := h.ingestOne(t, "C4-TXN", "INV-C4", "IG0000000001")

	// Wipe queue state completely & backdate invoice timestamp
	h.q.Flush()
	h.repo.ForceTimestampsForTest(id, time.Now().UTC().Add(-5*time.Minute))

	stats, err := h.sweeper.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.TransformRequeued != 1 || !h.q.HasPendingTask(queue.TypeTransform, id) {
		t.Fatalf("expected reconciler sweep to re-enqueue lost task, got %+v", stats)
	}
}

func TestChaosC5C6C9ResilienceReplayAndBadRuleSet(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)

	// C5: Handler retry / stale update leaves state & audit strictly consistent
	id5 := h.ingestOne(t, "C5-TXN", "INV-C5", "IG0000000001")
	_ = h.transH.HandleInvoice(ctx, id5)
	// Repeated transform call after advancing must be an idempotent no-op with valid audit chain
	if err := h.transH.HandleInvoice(ctx, id5); err != nil {
		t.Fatal(err)
	}
	ver5, err := h.repo.VerifyAuditScope(ctx, id5, nil)
	if err != nil || !ver5.Valid {
		t.Fatalf("C5 expected intact audit chain after retry, got %+v err=%v", ver5, err)
	}

	// C6: Replay processed batch 10 times -> 1 invoice per business key; different content flags conflict
	today := time.Now().UTC().Format("20060102")
	rawP := []byte(`{"billDocNo":"INV-C6","custId":"C102","custTin":"IG0000000001","postingDate":"` + today + `","curr":"MYR","items":[{"text":"Plan","qty":1,"price":"100.00","taxCode":"SST6"}]}`)
	var firstID string
	for i := 0; i < 10; i++ {
		req := ingest.BatchRequest{
			EntityID: memory.DemoEntityID, SourceSystem: "SAP", BatchRef: "C6-B-" + string(rune('A'+i)),
			DocumentType: domain.DocTypeInvoice, Records: []ingest.BatchRecord{{TxnID: "C6-TXN", Payload: rawP}},
		}
		rb, _ := json.Marshal(req)
		_, resp, _ := h.ing.IngestBatch(ctx, "", rb, req)
		if i == 0 {
			firstID = resp.Records[0].InvoiceID
		} else if resp.Records[0].InvoiceID != firstID || resp.Duplicates != 1 {
			t.Fatalf("C6 replay %d did not deduplicate cleanly: %+v", i, resp)
		}
	}
	conflictReq := ingest.BatchRequest{
		EntityID: memory.DemoEntityID, SourceSystem: "SAP", BatchRef: "C6-CONFLICT",
		DocumentType: domain.DocTypeInvoice, Records: []ingest.BatchRecord{{TxnID: "C6-TXN", Payload: []byte(`{"billDocNo":"INV-C6","custId":"C102","custTin":"IG0000000001","postingDate":"20261202","curr":"MYR","items":[{"text":"Tampered","qty":1,"price":"999.00","taxCode":"SST6"}]}`)}},
	}
	crb, _ := json.Marshal(conflictReq)
	_, cResp, _ := h.ing.IngestBatch(ctx, "", crb, conflictReq)
	if cResp.Conflicts != 1 {
		t.Fatalf("C6 expected DUPLICATE_CONFLICT on hash mismatch, got %+v", cResp)
	}

	// C9: Bad rule set without passing+failing golden fixtures cannot activate
	badDef := rules.Definition{
		Version: "bad-2026-99",
		Rules:   []rules.Rule{{Code: "TIN_MISSING", Type: "required", Field: "customer.tin", Severity: "ERROR"}},
	}
	if err := h.ruleH.Engine.ValidateActivationFixtures(ctx, badDef, memory.DemoEntityID, nil, h.repo); err == nil {
		t.Fatal("C9 expected bad rule set activation to be blocked")
	}
	active, _ := h.repo.GetActiveRuleSet(ctx)
	if active.Version != "2026-12-01.1" {
		t.Fatalf("C9 expected previous rule set 2026-12-01.1 to remain active, got %s", active.Version)
	}
}

func TestChaosC7RateLimit429AndC10UnknownLHDNCodeAndC11AuditTamper(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)

	// C7: Trigger 429 storm on second submission -> limiter pauses, submission reverts to PREPARED, drains on reset
	h.mock.SetFaults(mocklhdn.FaultConfig{RateLimitPerMin: 1, RetryAfterSeconds: 1})
	id7a := h.ingestOne(t, "C7-TXN-A", "INV-C7-A", "IG0000000001")
	_ = h.transH.HandleInvoice(ctx, id7a)
	_ = h.ruleH.HandleInvoice(ctx, id7a)
	_ = h.ublH.HandleInvoice(ctx, id7a)
	sub7a, _ := h.batcher.RunEntity(ctx, memory.DemoEntityID)
	_ = h.subH.HandleSend(ctx, sub7a) // uses the 1 permitted request in window

	id7b := h.ingestOne(t, "C7-TXN-B", "INV-C7-B", "IG0000000001")
	_ = h.transH.HandleInvoice(ctx, id7b)
	_ = h.ruleH.HandleInvoice(ctx, id7b)
	_ = h.ublH.HandleInvoice(ctx, id7b)
	sub7b, _ := h.batcher.RunEntity(ctx, memory.DemoEntityID)
	_ = h.subH.HandleSend(ctx, sub7b) // hits 429 -> pauses limiter & reverts to PREPARED
	sub7bState, _, _ := h.repo.GetSubmission(ctx, sub7b)
	if sub7bState.Status != "PREPARED" {
		t.Fatalf("C7 expected PREPARED revert on 429, got %s", sub7bState.Status)
	}
	// Clear rate limit & wait past 1s Retry-After -> drains cleanly
	h.mock.SetFaults(mocklhdn.FaultConfig{RateLimitPerMin: 1000})
	time.Sleep(1100 * time.Millisecond)
	if err := h.subH.HandleSend(ctx, sub7b); err != nil {
		t.Fatal(err)
	}
	_ = h.pollH.HandlePoll(ctx, sub7b, 1)
	inv7b, _ := h.repo.GetInvoice(ctx, id7b, nil)
	if inv7b.Status != domain.StatusAccepted {
		t.Fatalf("C7 expected ACCEPTED after 429 recovery, got %s", inv7b.Status)
	}

	// C10: Unknown error code raises LHDN_UNKNOWN
	h.mock.SetFaults(mocklhdn.FaultConfig{ForceUnknownCode: true, RateLimitPerMin: 1000})
	id10 := h.ingestOne(t, "C10-TXN", "INV-C10", "IG0000000001")
	_ = h.transH.HandleInvoice(ctx, id10)
	_ = h.ruleH.HandleInvoice(ctx, id10)
	_ = h.ublH.HandleInvoice(ctx, id10)
	sub10, _ := h.batcher.RunEntity(ctx, memory.DemoEntityID)
	_ = h.subH.HandleSend(ctx, sub10)
	_ = h.pollH.HandlePoll(ctx, sub10, 1)
	inv10, _ := h.repo.GetInvoice(ctx, id10, nil)
	errs10, _ := h.repo.GetValidationErrors(ctx, id10)
	if inv10.Status != domain.StatusRejected || len(errs10) == 0 || errs10[0].RuleCode != rules.ErrLHDNUnknown {
		t.Fatalf("C10 expected REJECTED with LHDN_UNKNOWN, got status=%s errs=%+v", inv10.Status, errs10)
	}

	// C11: Tampering with audit row fails verification
	if err := h.repo.TamperAuditEvent(id10, 1, "attacker"); err != nil {
		t.Fatal(err)
	}
	if err := h.sweeper.RunNightlyAuditCheckpoint(ctx); err != nil {
		t.Fatal(err)
	}
	res, _ := h.repo.VerifyAuditScope(ctx, id10, nil)
	if res.Valid {
		t.Fatal("C11 expected audit verification to detect tampering")
	}

	// C8: Webhook outage recovery check
	var whDown atomic.Bool
	whDown.Store(true)
	var whHits atomic.Int32
	whSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if whDown.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		whHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer whSrv.Close()
	_, _ = h.repo.SaveWebhookEndpoint(ctx, store.WebhookEndpoint{
		ID: "a1000000-0000-4000-8000-000000000001", EntityID: memory.DemoEntityID, URL: whSrv.URL, SecretRef: "env:SAP_WEBHOOK_SECRET", Active: true,
	})
	nowClock := time.Now().UTC()
	relay := notify.NewRelay(h.repo, "sec", time.Hour, h.metrics)
	relay.Now = func() time.Time { return nowClock }
	n1, _ := relay.FlushDue(ctx, 10)
	if n1 != 0 {
		t.Fatalf("expected 0 webhook deliveries while down, got %d", n1)
	}
	whDown.Store(false)
	nowClock = nowClock.Add(10 * time.Second)
	n2, _ := relay.FlushDue(ctx, 10)
	if n2 == 0 || whHits.Load() == 0 {
		t.Fatalf("expected webhook drain on recovery, got n2=%d hits=%d", n2, whHits.Load())
	}
}
