package queue

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"math/rand"
	"sync"
	"time"

	"github.com/hibiken/asynq"
)

const (
	TypeTransform   = "invoice:transform"
	TypeValidate    = "invoice:validate"
	TypeBuild       = "invoice:build"
	TypeSubmit      = "submit:send"
	TypePoll        = "poll:submission"
	TypePDF         = "pdf:render"
	TypeNotify      = "notify:relay"
	TypeInvestigate = "ai:investigate"
	TypeReconcile   = "reconcile:submission"
)

var Weights = map[string]int{
	"submit":    6,
	"poll":      5,
	"core":      4,
	"notify":    2,
	"pdf":       2,
	"ai":        1,
	"reconcile": 1,
}

type InvoicePayload struct {
	InvoiceID string `json:"invoice_id"`
}

type SubmissionPayload struct {
	SubmissionID string `json:"submission_id"`
}

// Enqueuer abstracts Asynq task enqueueing so tests can run cleanly with or without Redis.
type Enqueuer interface {
	EnqueueInvoice(ctx context.Context, taskType, queueName, invoiceID string, opts ...asynq.Option) error
	EnqueueSubmission(ctx context.Context, taskType, queueName, submissionID string, opts ...asynq.Option) error
	HasPendingTask(taskType, id string) bool
	Close() error
}

type Client struct {
	c   *asynq.Client
	ins *asynq.Inspector
}

func NewClient(redisAddr string) *Client {
	opt := asynq.RedisClientOpt{Addr: redisAddr}
	return &Client{
		c:   asynq.NewClient(opt),
		ins: asynq.NewInspector(opt),
	}
}

func (q *Client) Close() error {
	if q.ins != nil {
		_ = q.ins.Close()
	}
	if q.c != nil {
		return q.c.Close()
	}
	return nil
}

func (q *Client) enqueue(ctx context.Context, taskType, queueName string, payload any, opts ...asynq.Option) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	base := []asynq.Option{
		asynq.Queue(queueName),
		asynq.Unique(10 * time.Minute),
		asynq.MaxRetry(10),
		asynq.Timeout(60 * time.Second),
	}
	_, err = q.c.EnqueueContext(ctx, asynq.NewTask(taskType, b), append(base, opts...)...)
	if errors.Is(err, asynq.ErrDuplicateTask) {
		return nil // an identical task is already queued: treat as success
	}
	return err
}

func (q *Client) EnqueueInvoice(ctx context.Context, taskType, queueName, invoiceID string, opts ...asynq.Option) error {
	return q.enqueue(ctx, taskType, queueName, InvoicePayload{InvoiceID: invoiceID}, opts...)
}

func (q *Client) EnqueueSubmission(ctx context.Context, taskType, queueName, submissionID string, opts ...asynq.Option) error {
	return q.enqueue(ctx, taskType, queueName, SubmissionPayload{SubmissionID: submissionID}, opts...)
}

func (q *Client) HasPendingTask(taskType, id string) bool {
	if q.ins == nil {
		return false
	}
	for _, queueName := range []string{"poll", "core", "submit", "pdf", "notify", "reconcile", "ai"} {
		tasks, err := q.ins.ListPendingTasks(queueName)
		if err == nil {
			for _, t := range tasks {
				if t.Type == taskType && (string(t.Payload) == `{"invoice_id":"`+id+`"}` || string(t.Payload) == `{"submission_id":"`+id+`"}`) {
					return true
				}
			}
		}
		scheduled, err := q.ins.ListScheduledTasks(queueName)
		if err == nil {
			for _, t := range scheduled {
				if t.Type == taskType && (string(t.Payload) == `{"invoice_id":"`+id+`"}` || string(t.Payload) == `{"submission_id":"`+id+`"}`) {
					return true
				}
			}
		}
	}
	return false
}

// BackoffWithJitter implements full jitter: random delay in [0, min(cap, base*2^n)].
func BackoffWithJitter(n int, _ error, _ *asynq.Task) time.Duration {
	const base = 2 * time.Second
	const maxDelay = 10 * time.Minute
	if n < 0 {
		n = 0
	}
	exp := float64(base) * math.Pow(2, float64(n))
	if exp > float64(maxDelay) {
		exp = float64(maxDelay)
	}
	return time.Duration(rand.Float64() * exp)
}

func NewServer(redisAddr string, concurrency int, queues map[string]int) *asynq.Server {
	return asynq.NewServer(asynq.RedisClientOpt{Addr: redisAddr}, asynq.Config{
		Concurrency:    concurrency,
		Queues:         queues,
		RetryDelayFunc: BackoffWithJitter,
	})
}

// QueuedItem represents an in-memory queued task for deterministic tests and Chaos C4.
type QueuedItem struct {
	TaskType  string
	QueueName string
	ID        string
	Payload   []byte
	Enqueued  time.Time
}

// MemoryEnqueuer implements Enqueuer in memory with Flush() support for Chaos C4.
type MemoryEnqueuer struct {
	mu    sync.Mutex
	Items []QueuedItem
	seen  map[string]bool
}

func NewMemoryEnqueuer() *MemoryEnqueuer {
	return &MemoryEnqueuer{seen: make(map[string]bool)}
}

func (m *MemoryEnqueuer) EnqueueInvoice(_ context.Context, taskType, queueName, invoiceID string, _ ...asynq.Option) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := taskType + ":" + invoiceID
	if m.seen[k] {
		return nil // duplicate collapse
	}
	m.seen[k] = true
	b, _ := json.Marshal(InvoicePayload{InvoiceID: invoiceID})
	m.Items = append(m.Items, QueuedItem{TaskType: taskType, QueueName: queueName, ID: invoiceID, Payload: b, Enqueued: time.Now().UTC()})
	return nil
}

func (m *MemoryEnqueuer) EnqueueSubmission(_ context.Context, taskType, queueName, submissionID string, _ ...asynq.Option) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := taskType + ":" + submissionID
	if m.seen[k] {
		return nil
	}
	m.seen[k] = true
	b, _ := json.Marshal(SubmissionPayload{SubmissionID: submissionID})
	m.Items = append(m.Items, QueuedItem{TaskType: taskType, QueueName: queueName, ID: submissionID, Payload: b, Enqueued: time.Now().UTC()})
	return nil
}

func (m *MemoryEnqueuer) HasPendingTask(taskType, id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.seen[taskType+":"+id]
}

// Flush wipes all queued state, simulating Redis loss (Chaos C4).
func (m *MemoryEnqueuer) Flush() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Items = nil
	m.seen = make(map[string]bool)
}

func (m *MemoryEnqueuer) Drain() []QueuedItem {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.Items
	m.Items = nil
	m.seen = make(map[string]bool)
	return out
}

func (m *MemoryEnqueuer) Close() error { return nil }
