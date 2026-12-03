package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hibiken/asynq"

	"invoiceflow/internal/obs"
	"invoiceflow/internal/store"
)

// SignPayload produces the HMAC-SHA256 signature over "<timestamp>.<body>" (Section 13.4).
func SignPayload(secret string, tsUnix int64, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(strconv.FormatInt(tsUnix, 10) + "."))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifySignature validates a signed webhook payload within the allowed timestamp tolerance (e.g. 5 minutes).
func VerifySignature(secret, tsHeader, sigHeader string, body []byte, now time.Time, tolerance time.Duration) bool {
	tsUnix, err := strconv.ParseInt(tsHeader, 10, 64)
	if err != nil {
		return false
	}
	diff := now.Sub(time.Unix(tsUnix, 0))
	if diff < 0 {
		diff = -diff
	}
	if tolerance > 0 && diff > tolerance {
		return false
	}
	expected := SignPayload(secret, tsUnix, body)
	return hmac.Equal([]byte(expected), []byte(sigHeader))
}

type Relay struct {
	Repo        store.Repository
	HTTP        *http.Client
	Metrics     *obs.Metrics
	RetryWindow time.Duration
	DefaultSec  string
	Now         func() time.Time
}

func NewRelay(repo store.Repository, defaultSecret string, retryWindow time.Duration, m *obs.Metrics) *Relay {
	if retryWindow <= 0 {
		retryWindow = 72 * time.Hour
	}
	return &Relay{
		Repo:        repo,
		HTTP:        &http.Client{Timeout: 10 * time.Second},
		Metrics:     m,
		RetryWindow: retryWindow,
		DefaultSec:  defaultSecret,
		Now:         func() time.Time { return time.Now().UTC() },
	}
}

func (r *Relay) ProcessTask(ctx context.Context, _ *asynq.Task) error {
	_, err := r.FlushDue(ctx, 50)
	return err
}

// FlushDue delivers due outbox rows with HMAC signatures and replay IDs.
func (r *Relay) FlushDue(ctx context.Context, limit int) (int, error) {
	now := r.Now()
	due, err := r.Repo.FetchDueOutbox(ctx, now, limit)
	if err != nil {
		return 0, err
	}
	if r.Metrics != nil && len(due) > 0 {
		r.Metrics.OutboxLagSeconds.Set(now.Sub(due[0].CreatedAt).Seconds())
	} else if r.Metrics != nil {
		r.Metrics.OutboxLagSeconds.Set(0)
	}

	delivered := 0
	for _, ev := range due {
		eps, err := r.Repo.ListWebhookEndpoints(ctx, ev.EntityID)
		if err != nil {
			continue
		}
		if len(eps) == 0 {
			_ = r.Repo.MarkOutboxSent(ctx, ev.ID, ev.AggregateID)
			delivered++
			continue
		}

		var env struct {
			EventID string `json:"eventId"`
		}
		_ = json.Unmarshal(ev.Payload, &env)
		if env.EventID == "" {
			env.EventID = fmt.Sprintf("evt_%d", ev.ID)
		}

		var sendErr error
		for _, ep := range eps {
			secret := resolveSecret(ep.SecretRef, r.DefaultSec)
			if err := r.deliverOne(ctx, ep.URL, secret, env.EventID, ev.Topic, ev.Payload, now); err != nil {
				sendErr = err
				break
			}
		}

		if sendErr == nil {
			_ = r.Repo.MarkOutboxSent(ctx, ev.ID, ev.AggregateID)
			delivered++
			continue
		}

		dead := now.Sub(ev.CreatedAt) >= r.RetryWindow
		backoff := time.Duration(1<<min(ev.Attempts, 10)) * time.Second
		if backoff > 30*time.Minute {
			backoff = 30 * time.Minute
		}
		_ = r.Repo.RescheduleOutbox(ctx, ev.ID, ev.AggregateID, now.Add(backoff), sendErr.Error(), dead)
	}
	return delivered, nil
}

func (r *Relay) deliverOne(ctx context.Context, targetURL, secret, eventID, topic string, body []byte, now time.Time) error {
	ts := now.Unix()
	sig := SignPayload(secret, ts, body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-InvoiceFlow-Signature", sig)
	req.Header.Set("X-InvoiceFlow-Timestamp", strconv.FormatInt(ts, 10))
	req.Header.Set("X-InvoiceFlow-Event-Id", eventID)
	req.Header.Set("X-InvoiceFlow-Topic", topic)

	resp, err := r.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook target %s returned HTTP %d", targetURL, resp.StatusCode)
	}
	return nil
}

func resolveSecret(ref, def string) string {
	if strings.HasPrefix(ref, "env:") {
		if val := os.Getenv(strings.TrimPrefix(ref, "env:")); val != "" {
			return val
		}
	}
	if def != "" {
		return def
	}
	return "demo-sap-webhook-secret"
}
