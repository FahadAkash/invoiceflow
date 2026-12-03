package audit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// GenesisPrevHash is the 64-zero initial prev_hash for seq=1 per invoice.
var GenesisPrevHash = strings.Repeat("0", 64)

type Event struct {
	ID         int64          `json:"id,omitempty"`
	EntityID   string         `json:"entityId"`
	InvoiceID  string         `json:"invoiceId"`
	Seq        int            `json:"seq"`
	EventType  string         `json:"eventType"`
	From       string         `json:"from,omitempty"`
	To         string         `json:"to,omitempty"`
	Actor      string         `json:"actor"`
	Payload    map[string]any `json:"payload"`
	PrevHash   string         `json:"prevHash"`
	Hash       string         `json:"hash"`
	TraceID    string         `json:"traceId,omitempty"`
	CreatedAt  time.Time      `json:"createdAt"`
}

type hashBody struct {
	EntityID  string         `json:"entity_id"`
	InvoiceID string         `json:"invoice_id"`
	Seq       int            `json:"seq"`
	EventType string         `json:"event_type"`
	From      string         `json:"from"`
	To        string         `json:"to"`
	Actor     string         `json:"actor"`
	Payload   map[string]any `json:"payload"`
	CreatedAt string         `json:"created_at"`
}

// ComputeHash deterministically computes SHA-256(prev_hash || canonical_json(...)).
// encoding/json sorts map keys deterministically, ensuring repeatable verification.
func ComputeHash(prevHash string, e Event) (string, error) {
	payload := e.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	ts := e.CreatedAt.UTC().Truncate(time.Microsecond)
	body, err := json.Marshal(hashBody{
		EntityID:  e.EntityID,
		InvoiceID: e.InvoiceID,
		Seq:       e.Seq,
		EventType: e.EventType,
		From:      e.From,
		To:        e.To,
		Actor:     e.Actor,
		Payload:   payload,
		CreatedAt: ts.Format(time.RFC3339Nano),
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(append([]byte(prevHash), body...))
	return hex.EncodeToString(sum[:]), nil
}

// Append writes a hash-chained audit_events row inside the caller's PostgreSQL transaction (Section 11.5).
func Append(ctx context.Context, tx pgx.Tx, e Event) error {
	var seq int
	var prev string
	err := tx.QueryRow(ctx,
		`SELECT seq, hash FROM audit_events WHERE invoice_id = $1 ORDER BY seq DESC LIMIT 1`,
		e.InvoiceID).Scan(&seq, &prev)
	if errors.Is(err, pgx.ErrNoRows) {
		seq, prev = 0, GenesisPrevHash
	} else if err != nil {
		return err
	}
	seq++
	if e.Payload == nil {
		e.Payload = map[string]any{}
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	e.Seq = seq
	e.PrevHash = prev
	e.CreatedAt = now
	hash, err := ComputeHash(prev, e)
	if err != nil {
		return err
	}
	payloadJSON, err := json.Marshal(e.Payload)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx,
		`INSERT INTO audit_events
		   (entity_id, invoice_id, seq, event_type, from_status, to_status, actor, payload, prev_hash, hash, trace_id, created_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		e.EntityID, e.InvoiceID, seq, e.EventType, e.From, e.To, e.Actor, payloadJSON, prev, hash, e.TraceID, now)
	return err
}
