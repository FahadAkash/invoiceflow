package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"invoiceflow/internal/api"
	"invoiceflow/internal/auth"
	"invoiceflow/internal/config"
	"invoiceflow/internal/ingest"
	"invoiceflow/internal/iq"
	"invoiceflow/internal/lhdn"
	"invoiceflow/internal/queue"
	"invoiceflow/internal/rules"
	"invoiceflow/internal/store/memory"
	"invoiceflow/internal/store/objectstore"
)

func TestAPIAuthRBACIngestAndAuditVerify(t *testing.T) {
	cfg := config.Load()
	repo := memory.NewStore()
	objs := objectstore.NewMemoryStore()
	q := queue.NewMemoryEnqueuer()
	ing := &ingest.Service{Repo: repo, Objects: objs, Queue: q, MaxBatch: 1000}
	ruleH := &rules.Handler{Repo: repo, Engine: rules.NewEngine(), Queue: q}
	iqSvc := iq.NewService(repo, objs, iq.NewMockProvider("mock-v1"), "mock-v1", 500000, 800, nil)
	cb := lhdn.NewCircuitBreaker(lhdn.BreakerConfig{}, nil)

	e := api.NewServer(api.Deps{
		Cfg: cfg, Repo: repo, Objects: objs, Queue: q, Ingest: ing,
		Rules: ruleH, Circuit: cb, IQ: iqSvc,
	})

	tokFinance, _ := auth.IssueToken(cfg.JWTSecret, cfg.JWTIssuer, "finance@demo.invoiceflow.local", auth.RoleFinance, []string{memory.DemoEntityID}, time.Hour)
	tokSupport, _ := auth.IssueToken(cfg.JWTSecret, cfg.JWTIssuer, "support@demo.invoiceflow.local", auth.RoleSupport, []string{memory.DemoEntityID}, time.Hour)
	tokAuditor, _ := auth.IssueToken(cfg.JWTSecret, cfg.JWTIssuer, "auditor@demo.invoiceflow.local", auth.RoleAuditor, []string{memory.DemoEntityID}, time.Hour)

	// Unauthenticated request -> 401 RFC 7807
	reqUnauth := httptest.NewRequest(http.MethodGet, "/api/v1/invoices", nil)
	recUnauth := httptest.NewRecorder()
	e.ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized || !strings.Contains(recUnauth.Body.String(), "UNAUTHORIZED") {
		t.Fatalf("expected 401 RFC7807, got %d %s", recUnauth.Code, recUnauth.Body.String())
	}

	// SUPPORT cannot ingest -> 403
	body := `{"entityId":"6f1d2c9e-0000-4000-8000-000000000001","sourceSystem":"SAP","batchRef":"B-API-1","records":[{"txnId":"T-1","payload":{"billDocNo":"INV-API-1","custId":"C102","custTin":"IG0000000001","postingDate":"20261202","curr":"MYR","items":[{"text":"Plan","qty":1,"price":"100.00","taxCode":"SST6"}]}}]}`
	reqForbidden := httptest.NewRequest(http.MethodPost, "/api/v1/invoices:batch", strings.NewReader(body))
	reqForbidden.Header.Set("Authorization", "Bearer "+tokSupport)
	reqForbidden.Header.Set("Content-Type", "application/json")
	recForbidden := httptest.NewRecorder()
	e.ServeHTTP(recForbidden, reqForbidden)
	if recForbidden.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for SUPPORT ingest, got %d", recForbidden.Code)
	}

	// FINANCE ingests batch -> 202 + X-Trace-Id
	reqIng := httptest.NewRequest(http.MethodPost, "/api/v1/invoices:batch", strings.NewReader(body))
	reqIng.Header.Set("Authorization", "Bearer "+tokFinance)
	reqIng.Header.Set("Content-Type", "application/json")
	recIng := httptest.NewRecorder()
	e.ServeHTTP(recIng, reqIng)
	if recIng.Code != http.StatusAccepted || recIng.Header().Get("X-Trace-Id") == "" {
		t.Fatalf("expected 202 with X-Trace-Id, got %d %s", recIng.Code, recIng.Body.String())
	}
	var resp ingest.BatchResponse
	_ = json.Unmarshal(recIng.Body.Bytes(), &resp)
	invID := resp.Records[0].InvoiceID

	// AUDITOR verifies audit hash chain
	reqAud := httptest.NewRequest(http.MethodGet, "/api/v1/audit/verify?invoiceId="+invID, nil)
	reqAud.Header.Set("Authorization", "Bearer "+tokAuditor)
	recAud := httptest.NewRecorder()
	e.ServeHTTP(recAud, reqAud)
	if recAud.Code != http.StatusOK || !bytes.Contains(recAud.Body.Bytes(), []byte(`"valid":true`)) {
		t.Fatalf("expected valid audit verification, got %d %s", recAud.Code, recAud.Body.String())
	}

	// CSV Export honors filters
	reqCSV := httptest.NewRequest(http.MethodGet, "/api/v1/exports/invoices.csv", nil)
	reqCSV.Header.Set("Authorization", "Bearer "+tokFinance)
	recCSV := httptest.NewRecorder()
	e.ServeHTTP(recCSV, reqCSV)
	if recCSV.Code != http.StatusOK || !strings.Contains(recCSV.Body.String(), invID) {
		t.Fatalf("expected CSV containing %s, got %d", invID, recCSV.Code)
	}
}
