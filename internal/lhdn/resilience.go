package lhdn

import (
	"context"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"invoiceflow/internal/obs"
)

// TokenSource caches OAuth2 bearer tokens and invalidates on 401.
type TokenSource interface {
	Token(ctx context.Context, entityID string) (string, error)
	Invalidate(ctx context.Context, entityID string)
}

type CachedTokenSource struct {
	Client Client
	Redis  *redis.Client
	Skew   time.Duration

	mu     sync.Mutex
	local  map[string]cachedTok
}

type cachedTok struct {
	value     string
	expiresAt time.Time
}

func NewTokenSource(c Client, rdb *redis.Client, skew time.Duration) *CachedTokenSource {
	if skew <= 0 {
		skew = 5 * time.Minute
	}
	return &CachedTokenSource{Client: c, Redis: rdb, Skew: skew, local: make(map[string]cachedTok)}
}

func (t *CachedTokenSource) Token(ctx context.Context, entityID string) (string, error) {
	if t.Redis != nil {
		if val, err := t.Redis.Get(ctx, "lhdn:token:"+entityID).Result(); err == nil && val != "" {
			return val, nil
		}
	} else {
		t.mu.Lock()
		tok, ok := t.local[entityID]
		t.mu.Unlock()
		if ok && time.Now().Add(t.Skew).Before(tok.expiresAt) {
			return tok.value, nil
		}
	}

	val, ttl, err := t.Client.Authenticate(ctx)
	if err != nil {
		return "", err
	}
	if t.Redis != nil {
		cacheTTL := ttl - t.Skew
		if cacheTTL <= 0 {
			cacheTTL = ttl / 2
		}
		if cacheTTL > 0 {
			_ = t.Redis.Set(ctx, "lhdn:token:"+entityID, val, cacheTTL).Err()
		}
	} else {
		t.mu.Lock()
		t.local[entityID] = cachedTok{value: val, expiresAt: time.Now().Add(ttl)}
		t.mu.Unlock()
	}
	return val, nil
}

func (t *CachedTokenSource) Invalidate(ctx context.Context, entityID string) {
	if t.Redis != nil {
		_ = t.Redis.Del(ctx, "lhdn:token:"+entityID).Err()
		return
	}
	t.mu.Lock()
	delete(t.local, entityID)
	t.mu.Unlock()
}

// RateLimiter enforces per-entity token bucket rate limits and 429 Retry-After pauses.
type RateLimiter interface {
	Allow(ctx context.Context, entityID, endpoint string) (allowed bool, wait time.Duration)
	Pause(ctx context.Context, entityID, endpoint string, d time.Duration)
}

type TokenBucketLimiter struct {
	Redis      *redis.Client
	RatePerMin int
	Metrics    *obs.Metrics

	mu         sync.Mutex
	pausedTill map[string]time.Time
	buckets    map[string]*localBucket
}

type localBucket struct {
	tokens float64
	last   time.Time
}

func NewRateLimiter(rdb *redis.Client, ratePerMin int, m *obs.Metrics) *TokenBucketLimiter {
	if ratePerMin <= 0 {
		ratePerMin = 60
	}
	return &TokenBucketLimiter{
		Redis:      rdb,
		RatePerMin: ratePerMin,
		Metrics:    m,
		pausedTill: make(map[string]time.Time),
		buckets:    make(map[string]*localBucket),
	}
}

func (l *TokenBucketLimiter) Allow(ctx context.Context, entityID, endpoint string) (bool, time.Duration) {
	key := entityID + ":" + endpoint
	if l.Redis != nil {
		if ttl, err := l.Redis.TTL(ctx, "lhdn:pause:"+key).Result(); err == nil && ttl > 0 {
			if l.Metrics != nil {
				l.Metrics.RateLimitWaits.WithLabelValues(endpoint).Inc()
			}
			return false, ttl
		}
		winKey := "lhdn:rate:" + key + ":" + time.Now().UTC().Format("200601021504")
		cnt, err := l.Redis.Incr(ctx, winKey).Result()
		if err == nil {
			if cnt == 1 {
				_ = l.Redis.Expire(ctx, winKey, 70*time.Second).Err()
			}
			if int(cnt) > l.RatePerMin {
				if l.Metrics != nil {
					l.Metrics.RateLimitWaits.WithLabelValues(endpoint).Inc()
				}
				return false, 2 * time.Second
			}
			return true, 0
		}
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if until, ok := l.pausedTill[key]; ok && now.Before(until) {
		if l.Metrics != nil {
			l.Metrics.RateLimitWaits.WithLabelValues(endpoint).Inc()
		}
		return false, time.Until(until)
	}
	b, ok := l.buckets[key]
	if !ok {
		b = &localBucket{tokens: float64(l.RatePerMin), last: now}
		l.buckets[key] = b
	}
	elapsed := now.Sub(b.last).Minutes()
	b.tokens += elapsed * float64(l.RatePerMin)
	if b.tokens > float64(l.RatePerMin) {
		b.tokens = float64(l.RatePerMin)
	}
	b.last = now
	if b.tokens < 1.0 {
		if l.Metrics != nil {
			l.Metrics.RateLimitWaits.WithLabelValues(endpoint).Inc()
		}
		return false, time.Second
	}
	b.tokens -= 1.0
	return true, 0
}

func (l *TokenBucketLimiter) Pause(ctx context.Context, entityID, endpoint string, d time.Duration) {
	if d <= 0 {
		d = 5 * time.Second
	}
	key := entityID + ":" + endpoint
	if l.Redis != nil {
		_ = l.Redis.Set(ctx, "lhdn:pause:"+key, "1", d).Err()
		return
	}
	l.mu.Lock()
	l.pausedTill[key] = time.Now().Add(d)
	l.mu.Unlock()
}

// CircuitState values match Prometheus gauge invoiceflow_circuit_state: 0 closed, 1 half-open, 2 open.
const (
	CircuitClosed   = 0
	CircuitHalfOpen = 1
	CircuitOpen     = 2
)

// CircuitBreaker protects LHDN edge calls (Section 10.4 & 14.6).
type CircuitBreaker interface {
	IsOpen(ctx context.Context, entityID string) (wait time.Duration, open bool)
	RecordSuccess(ctx context.Context, entityID string)
	RecordFailure(ctx context.Context, entityID string, kind Kind)
	State(ctx context.Context, entityID string) int
}

type BreakerConfig struct {
	ConsecutiveFailures int
	FailureRate         float64
	Window              time.Duration
	OpenMin             time.Duration
	OpenMax             time.Duration
	MinWindowRequests   int
}

type DefaultCircuitBreaker struct {
	Cfg     BreakerConfig
	Metrics *obs.Metrics
	Now     func() time.Time

	mu     sync.Mutex
	states map[string]*entityCircuit
}

type entityCircuit struct {
	state            int
	consecutiveFails int
	openUntil        time.Time
	openDuration     time.Duration
	probeInFlight    bool
	samples          []outcomeSample
}

type outcomeSample struct {
	at      time.Time
	failure bool
}

func NewCircuitBreaker(cfg BreakerConfig, m *obs.Metrics) *DefaultCircuitBreaker {
	if cfg.ConsecutiveFailures <= 0 {
		cfg.ConsecutiveFailures = 5
	}
	if cfg.FailureRate <= 0 {
		cfg.FailureRate = 0.5
	}
	if cfg.Window <= 0 {
		cfg.Window = 30 * time.Second
	}
	if cfg.OpenMin <= 0 {
		cfg.OpenMin = 30 * time.Second
	}
	if cfg.OpenMax <= 0 {
		cfg.OpenMax = 5 * time.Minute
	}
	if cfg.MinWindowRequests <= 0 {
		cfg.MinWindowRequests = 20
	}
	return &DefaultCircuitBreaker{
		Cfg:     cfg,
		Metrics: m,
		Now:     func() time.Time { return time.Now().UTC() },
		states:  make(map[string]*entityCircuit),
	}
}

func (cb *DefaultCircuitBreaker) getLocked(entityID string) *entityCircuit {
	st, ok := cb.states[entityID]
	if !ok {
		st = &entityCircuit{state: CircuitClosed, openDuration: cb.Cfg.OpenMin}
		cb.states[entityID] = st
	}
	return st
}

func (cb *DefaultCircuitBreaker) IsOpen(_ context.Context, entityID string) (time.Duration, bool) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	st := cb.getLocked(entityID)
	now := cb.Now()

	switch st.state {
	case CircuitOpen:
		if now.Before(st.openUntil) {
			return st.openUntil.Sub(now), true
		}
		// Transition to half-open allowing a single probe.
		st.state = CircuitHalfOpen
		st.probeInFlight = true
		cb.publishState(entityID, st.state)
		return 0, false
	case CircuitHalfOpen:
		if st.probeInFlight {
			return 2 * time.Second, true
		}
		st.probeInFlight = true
		return 0, false
	default:
		return 0, false
	}
}

func (cb *DefaultCircuitBreaker) RecordSuccess(_ context.Context, entityID string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	st := cb.getLocked(entityID)
	now := cb.Now()
	st.state = CircuitClosed
	st.consecutiveFails = 0
	st.openDuration = cb.Cfg.OpenMin
	st.probeInFlight = false
	st.samples = append(pruneSamples(st.samples, now.Add(-cb.Cfg.Window)), outcomeSample{at: now, failure: false})
	cb.publishState(entityID, st.state)
}

func (cb *DefaultCircuitBreaker) RecordFailure(_ context.Context, entityID string, kind Kind) {
	// 429 rate-limiting and client request-shape bugs do not trip the upstream outage breaker.
	if kind == KindRateLimited || kind == KindRequest || kind == KindAuth {
		return
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()
	st := cb.getLocked(entityID)
	now := cb.Now()

	if st.state == CircuitHalfOpen {
		// Probe failed: double open duration up to OpenMax.
		st.probeInFlight = false
		st.openDuration *= 2
		if st.openDuration > cb.Cfg.OpenMax {
			st.openDuration = cb.Cfg.OpenMax
		}
		st.state = CircuitOpen
		st.openUntil = now.Add(st.openDuration)
		cb.publishState(entityID, st.state)
		return
	}

	st.consecutiveFails++
	st.samples = append(pruneSamples(st.samples, now.Add(-cb.Cfg.Window)), outcomeSample{at: now, failure: true})

	failCount := 0
	for _, s := range st.samples {
		if s.failure {
			failCount++
		}
	}
	rateTripped := len(st.samples) >= cb.Cfg.MinWindowRequests && float64(failCount)/float64(len(st.samples)) > cb.Cfg.FailureRate
	if st.consecutiveFails >= cb.Cfg.ConsecutiveFailures || rateTripped {
		st.state = CircuitOpen
		st.openUntil = now.Add(st.openDuration)
		cb.publishState(entityID, st.state)
	}
}

func (cb *DefaultCircuitBreaker) State(_ context.Context, entityID string) int {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return cb.getLocked(entityID).state
}

func (cb *DefaultCircuitBreaker) publishState(entityID string, state int) {
	if cb.Metrics != nil {
		cb.Metrics.CircuitState.WithLabelValues(entityID).Set(float64(state))
	}
}

func pruneSamples(samples []outcomeSample, cutoff time.Time) []outcomeSample {
	idx := 0
	for _, s := range samples {
		if !s.at.Before(cutoff) {
			samples[idx] = s
			idx++
		}
	}
	return samples[:idx]
}
