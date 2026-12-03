package ingest_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"invoiceflow/internal/ingest"
	"invoiceflow/internal/queue"
	"invoiceflow/internal/store/memory"
	"invoiceflow/internal/store/objectstore"
)

func TestIngestIdempotencyAndConflict(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewStore()
	objs := objectstore.NewMemoryStore()
	q := queue.NewMemoryEnqueuer()
	svc := &ingest.Service{Repo: repo, Objects: objs, Queue: q, MaxBatch: 1000}

	req := ingest.BatchRequest{
		EntityID:     memory.DemoEntityID,
		SourceSystem: "SAP",
		BatchRef:     "2026-12-BILLRUN-01",
		Records: []ingest.BatchRecord{
			{TxnID: "TXN-88231", Payload: json.RawMessage(`{"billDocNo":"INV-2026-000123","custId":"C102","postingDate":"20261201","curr":"MYR","items":[{"text":"Postpaid","qty":1,"price":"1000.00","taxCode":"SST6"}]}`)},
		},
	}
	raw, _ := json.Marshal(req)

	// Replay 10 times with different batchRefs -> still 1 invoice per business key (Chaos C6)
	var firstInvID string
	for i := 0; i < 10; i++ {
		r := req
		if i > 0 {
			r.BatchRef = "2026-12-BILLRUN-REPLAY-" + string(rune('A'+i))
		}
		rb, _ := json.Marshal(r)
		code, resp, err := svc.IngestBatch(ctx, "", rb, r)
		if err != nil || code != http.StatusAccepted {
			t.Fatalf("attempt %d failed: code=%d err=%v", i, code, err)
		}
		if i == 0 {
			firstInvID = resp.Records[0].InvoiceID
			if resp.Accepted != 1 || resp.Records[0].Outcome != "CREATED" {
				t.Fatalf("expected CREATED on first ingest, got %+v", resp)
			}
		} else {
			if resp.Duplicates != 1 || resp.Records[0].Outcome != "DUPLICATE" || resp.Records[0].InvoiceID != firstInvID {
				t.Fatalf("expected DUPLICATE pointing to %s, got %+v", firstInvID, resp)
			}
		}
	}

	// Same key + different raw payload content -> DUPLICATE_CONFLICT
	reqConflict := req
	reqConflict.BatchRef = "2026-12-BILLRUN-CONFLICT"
	reqConflict.Records = []ingest.BatchRecord{
		{TxnID: "TXN-88231", Payload: json.RawMessage(`{"billDocNo":"INV-2026-000123","custId":"C102","postingDate":"20261201","curr":"MYR","items":[{"text":"Postpaid","qty":1,"price":"9999.00","taxCode":"SST6"}]}`)},
	}
	rcb, _ := json.Marshal(reqConflict)
	_, respConf, err := svc.IngestBatch(ctx, "", rcb, reqConflict)
	if err != nil || respConf.Conflicts != 1 || respConf.Records[0].Outcome != "CONFLICT" {
		t.Fatalf("expected CONFLICT, got %+v err=%v", respConf, err)
	}

	// Idempotency-Key replay vs mismatch (422)
	code1, resp1, _ := svc.IngestBatch(ctx, "idem-key-1", raw, req)
	code2, resp2, _ := svc.IngestBatch(ctx, "idem-key-1", raw, req)
	if code1 != 202 || code2 != 202 || resp1.BatchID != resp2.BatchID {
		t.Fatalf("expected idempotency-key replay, got %d/%d", code1, code2)
	}
	codeMismatch, _, err := svc.IngestBatch(ctx, "idem-key-1", []byte(`{"different":true}`), req)
	if codeMismatch != http.StatusUnprocessableEntity || err == nil {
		t.Fatalf("expected 422 on Idempotency-Key body mismatch, got %d", codeMismatch)
	}
}

func TestNDJSONAndCSVFileDrop(t *testing.T) {
	ctx := context.Background()
	svc := &ingest.Service{
		Repo:     memory.NewStore(),
		Objects:  objectstore.NewMemoryStore(),
		Queue:    queue.NewMemoryEnqueuer(),
		MaxBatch: 1000,
	}

	ndjson := `{"txnId":"ND-1","payload":{"billDocNo":"INV-ND-1","custId":"C101","postingDate":"20261201","curr":"MYR","items":[{"text":"Plan","qty":1,"price":"10.00","taxCode":"SST6"}]}}` + "\n"
	respND, err := svc.IngestNDJSON(ctx, memory.DemoEntityID, "SAP", "ND-BATCH-1", strings.NewReader(ndjson))
	if err != nil || respND.Accepted != 1 {
		t.Fatalf("NDJSON ingest failed: %+v err=%v", respND, err)
	}

	csvData := "txnId,billDocNo,custId,custTin,postingDate,curr,text,qty,price,taxCode\nCSV-1,INV-CSV-1,C101,IG0000000101,20261201,MYR,Fiber,1,100.00,SST6\n"
	respCSV, err := svc.IngestCSV(ctx, memory.DemoEntityID, "SAP", "CSV-BATCH-1", strings.NewReader(csvData))
	if err != nil || respCSV.Accepted != 1 {
		t.Fatalf("CSV ingest failed: %+v err=%v", respCSV, err)
	}
}
