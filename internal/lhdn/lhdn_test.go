package lhdn_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"invoiceflow/internal/lhdn"
)

func TestClassifyTransportAndStatus(t *testing.T) {
	if e := lhdn.Classify(0, 0, false, errors.New("dial tcp timeout")); e.Kind != lhdn.KindTransient {
		t.Fatalf("expected KindTransient, got %v", e.Kind)
	}
	if e := lhdn.Classify(0, 0, true, errors.New("EOF")); e.Kind != lhdn.KindAmbiguous {
		t.Fatalf("expected KindAmbiguous, got %v", e.Kind)
	}
	if e := lhdn.Classify(http.StatusTooManyRequests, 7*time.Second, true, nil); e.Kind != lhdn.KindRateLimited || e.RetryAfter != 7*time.Second {
		t.Fatalf("expected KindRateLimited 7s, got %+v", e)
	}
	if e := lhdn.Classify(http.StatusUnauthorized, 0, true, nil); e.Kind != lhdn.KindAuth {
		t.Fatalf("expected KindAuth, got %v", e.Kind)
	}
	if e := lhdn.Classify(http.StatusBadGateway, 0, true, nil); e.Kind != lhdn.KindServer {
		t.Fatalf("expected KindServer, got %v", e.Kind)
	}
	if e := lhdn.Classify(http.StatusBadRequest, 0, true, nil); e.Kind != lhdn.KindRequest {
		t.Fatalf("expected KindRequest, got %v", e.Kind)
	}
}

func TestCircuitBreakerOpenHalfOpenClose(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	cb := lhdn.NewCircuitBreaker(lhdn.BreakerConfig{
		ConsecutiveFailures: 5,
		OpenMin:             30 * time.Second,
		OpenMax:             5 * time.Minute,
	}, nil)
	cb.Now = func() time.Time { return now }

	ctx := context.Background()
	for i := 0; i < 4; i++ {
		cb.RecordFailure(ctx, "ent-1", lhdn.KindServer)
		if _, open := cb.IsOpen(ctx, "ent-1"); open {
			t.Fatalf("breaker opened prematurely on failure %d", i+1)
		}
	}
	// 5th consecutive failure trips open
	cb.RecordFailure(ctx, "ent-1", lhdn.KindServer)
	if wait, open := cb.IsOpen(ctx, "ent-1"); !open || wait != 30*time.Second {
		t.Fatalf("expected open 30s, got open=%v wait=%v", open, wait)
	}

	// Advance past 30s -> single half-open probe allowed
	now = now.Add(31 * time.Second)
	if _, open := cb.IsOpen(ctx, "ent-1"); open {
		t.Fatal("expected single half-open probe to be permitted")
	}
	if _, open := cb.IsOpen(ctx, "ent-1"); !open {
		t.Fatal("expected concurrent second probe while half-open to be rejected")
	}
	cb.RecordSuccess(ctx, "ent-1")
	if cb.State(ctx, "ent-1") != lhdn.CircuitClosed {
		t.Fatal("expected breaker closed after probe success")
	}
}
