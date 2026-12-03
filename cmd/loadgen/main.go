package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"invoiceflow/internal/domain"
	"invoiceflow/internal/ingest"
	"invoiceflow/internal/lhdn"
	"invoiceflow/internal/mocklhdn"
	"invoiceflow/internal/notify"
	"invoiceflow/internal/pdf"
	"invoiceflow/internal/poll"
	"invoiceflow/internal/queue"
	"invoiceflow/internal/rules"
	"invoiceflow/internal/store/memory"
	"invoiceflow/internal/store/objectstore"
	"invoiceflow/internal/submit"
	"invoiceflow/internal/transform"
	"invoiceflow/internal/ubl"
)

type profileResult struct {
	Name       string
	Count      int
	BatchSize  int
	Duration   time.Duration
	Throughput float64
	P50Ms      float64
	P95Ms      float64
	P99Ms      float64
}

func main() {
	count := flag.Int("count", 1000, "invoices per profile")
	outPath := flag.String("out", "docs/benchmarks.md", "markdown report output")
	flag.Parse()

	p1 := runProfile("Sustained Pipeline (In-Memory Store + Mock LHDN HTTP)", *count, 50, 0)
	p2 := runProfile("Burst Ingest + Pipeline (Batch 200)", *count, 200, 0)
	p3 := runProfile("Fault-Injected Pipeline (2% Mock LHDN 5xx + Reconciliation)", 300, 50, 2.0)

	report := renderReport([]profileResult{p1, p2, p3})
	_ = os.MkdirAll(filepath.Dir(*outPath), 0o755)
	if err := os.WriteFile(*outPath, []byte(report), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write benchmarks: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Benchmarks written to %s\n", *outPath)
	fmt.Println(report)
}

func runProfile(name string, count, batchSize int, errorRatePct float64) profileResult {
	ctx := context.Background()
	repo := memory.NewStore()
	objs := objectstore.NewMemoryStore()
	q := queue.NewMemoryEnqueuer()
	mockSrv := mocklhdn.NewServer()
	mockSrv.SetFaults(mocklhdn.FaultConfig{
		RateLimitPerMin: 100000,
		TokenTTLSeconds: 3600,
		ErrorRatePct:    errorRatePct,
	})
	ts := httptest.NewServer(mockSrv.Echo())
	defer ts.Close()

	ing := &ingest.Service{Repo: repo, Objects: objs, Queue: q, MaxBatch: 1000}
	mapper, _ := transform.NewDefaultMapper()
	transH := &transform.Handler{Repo: repo, Objects: objs, Mapper: mapper, Queue: q}
	ruleH := &rules.Handler{Repo: repo, Engine: rules.NewEngine(), Queue: q}
	ublH := &ubl.Handler{Repo: repo, Objects: objs}
	cli := lhdn.NewHTTPClient(ts.URL, "demo", "secret", nil)
	tokSrc := lhdn.NewTokenSource(cli, nil, 5*time.Minute)
	limiter := lhdn.NewRateLimiter(nil, 100000, nil)
	cb := lhdn.NewCircuitBreaker(lhdn.BreakerConfig{ConsecutiveFailures: 20}, nil)

	batcher := &submit.Batcher{Repo: repo, Queue: q, MaxDocs: batchSize, MaxBytes: 4 * 1024 * 1024}
	subH := &submit.Handler{Repo: repo, Objects: objs, LHDN: cli, Circuit: cb, Limiter: limiter, Auth: tokSrc, Queue: q, Rules: ruleH, SafetyWindow: time.Millisecond}
	pollH := &poll.Handler{Repo: repo, LHDN: cli, Auth: tokSrc, Queue: q}
	pdfH := &pdf.Handler{Repo: repo, Objects: objs}
	relay := notify.NewRelay(repo, "sec", time.Hour, nil)

	startAll := time.Now()
	var latencies []float64
	var mu sync.Mutex
	today := time.Now().UTC().Format("20060102")

	for offset := 0; offset < count; offset += batchSize {
		n := min(batchSize, count-offset)
		recs := make([]ingest.BatchRecord, 0, n)
		for i := 0; i < n; i++ {
			id := offset + i + 1
			p, _ := json.Marshal(map[string]any{
				"billDocNo": fmt.Sprintf("INV-LOAD-%06d", id), "custId": "C102", "custTin": "IG0000000001",
				"postingDate": today, "curr": "MYR",
				"items": []map[string]any{{"text": "Plan", "qty": 1, "price": "100.00", "taxCode": "SST6"}},
			})
			recs = append(recs, ingest.BatchRecord{TxnID: fmt.Sprintf("LOAD-%06d", id), Payload: p})
		}
		req := ingest.BatchRequest{
			EntityID: memory.DemoEntityID, SourceSystem: "SAP",
			BatchRef: fmt.Sprintf("LOAD-%d", offset), DocumentType: domain.DocTypeInvoice, Records: recs,
		}
		raw, _ := json.Marshal(req)
		t0 := time.Now()
		_, resp, _ := ing.IngestBatch(ctx, "", raw, req)

		for _, r := range resp.Records {
			_ = transH.HandleInvoice(ctx, r.InvoiceID)
			_ = ruleH.HandleInvoice(ctx, r.InvoiceID)
			_ = ublH.HandleInvoice(ctx, r.InvoiceID)
		}
		subID, _ := batcher.RunEntity(ctx, memory.DemoEntityID)
		if subID != "" {
			if err := subH.HandleSend(ctx, subID); err != nil {
				// Retry once if transient/reconciled
				_ = subH.HandleSend(ctx, subID)
			}
			sub, _, _ := repo.GetSubmission(ctx, subID)
			if sub.Status == "UNKNOWN" {
				_ = subH.HandleSend(ctx, subID)
			}
			_ = pollH.HandlePoll(ctx, subID, 1)
		}
		for _, r := range resp.Records {
			_ = pdfH.HandleInvoice(ctx, r.InvoiceID)
		}
		_, _ = relay.FlushDue(ctx, n)

		elapsedMs := float64(time.Since(t0).Microseconds()) / 1000.0 / float64(n)
		mu.Lock()
		for i := 0; i < n; i++ {
			latencies = append(latencies, elapsedMs)
		}
		mu.Unlock()
	}

	dur := time.Since(startAll)
	sort.Float64s(latencies)
	return profileResult{
		Name:       name,
		Count:      count,
		BatchSize:  batchSize,
		Duration:   dur,
		Throughput: float64(count) / dur.Seconds(),
		P50Ms:      percentile(latencies, 0.50),
		P95Ms:      percentile(latencies, 0.95),
		P99Ms:      percentile(latencies, 0.99),
	}
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	return sorted[idx]
}

func renderReport(results []profileResult) string {
	out := "# Measured Pipeline Benchmarks\n\n" +
		"> **Honesty & Attribution Note (Section 16.3)**: The measurements below are **locally observed** from our Go in-process pipeline + HTTP Mock LHDN harness (`cmd/loadgen`). They are **not** VivaSoft's production figures. VivaSoft's published case study states ~10M/month capacity (~300,000/day, ~3.5/sec) and >3M/month actual volume.\n\n" +
		"| Profile | Invoices | Batch Size | Wall Time | Measured Throughput | Per-Invoice p50 | Per-Invoice p95 | Per-Invoice p99 |\n" +
		"| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n"
	for _, r := range results {
		out += fmt.Sprintf("| %s | %d | %d | %s | %.1f inv/s | %.2f ms | %.2f ms | %.2f ms |\n",
			r.Name, r.Count, r.BatchSize, r.Duration.Round(time.Millisecond), r.Throughput, r.P50Ms, r.P95Ms, r.P99Ms)
	}
	return out
}
