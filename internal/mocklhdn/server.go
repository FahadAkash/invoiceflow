package mocklhdn

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"invoiceflow/internal/lhdn"
)

// FaultConfig mirrors all 10 fault injection modes in Section 11.6.
type FaultConfig struct {
	LatencyMs          int     `json:"latencyMs"`
	ErrorRatePct       float64 `json:"errorRatePct"`
	OutageUntilUnix    int64   `json:"outageUntilUnix"`
	RateLimitPerMin    int     `json:"rateLimitPerMin"`
	RetryAfterSeconds  int     `json:"retryAfterSeconds"`
	AmbiguousDropNext  int     `json:"ambiguousDropNext"`
	SlowValidationSec  int     `json:"slowValidationSec"`
	ForceUnknownCode   bool    `json:"forceUnknownCode"`
	TokenTTLSeconds    int     `json:"tokenTtlSeconds"`
}

type storedSub struct {
	uid          string
	createdAt    time.Time
	readyAt      time.Time
	docs         []lhdn.SubmitDocument
	outcomes     []lhdn.DocumentSummary
	cancelledMap map[string]bool
}

type Server struct {
	mu          sync.Mutex
	faults      FaultConfig
	tokens      map[string]time.Time
	submissions map[string]*storedSub
	byCode      map[string]string
	reqCounter  int
	reqWindow   time.Time
}

func NewServer() *Server {
	return &Server{
		faults: FaultConfig{
			RateLimitPerMin:   10000,
			RetryAfterSeconds: 2,
			TokenTTLSeconds:   3600,
		},
		tokens:      make(map[string]time.Time),
		submissions: make(map[string]*storedSub),
		byCode:      make(map[string]string),
		reqWindow:   time.Now(),
	}
}

func (s *Server) SetFaults(cfg FaultConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cfg.TokenTTLSeconds <= 0 {
		cfg.TokenTTLSeconds = 3600
	}
	if cfg.RateLimitPerMin <= 0 {
		cfg.RateLimitPerMin = 10000
	}
	if cfg.RetryAfterSeconds <= 0 {
		cfg.RetryAfterSeconds = 2
	}
	s.faults = cfg
}

func (s *Server) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens = make(map[string]time.Time)
	s.submissions = make(map[string]*storedSub)
	s.byCode = make(map[string]string)
	s.reqCounter = 0
}

func (s *Server) SubmissionCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.submissions)
}

func (s *Server) Echo() *echo.Echo {
	e := echo.New()
	e.HideBanner = true

	e.GET("/healthz", func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
	})

	e.GET("/admin/faults", func(c echo.Context) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		return c.JSON(http.StatusOK, s.faults)
	})

	e.POST("/admin/faults", func(c echo.Context) error {
		var cfg FaultConfig
		if err := c.Bind(&cfg); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
		}
		s.SetFaults(cfg)
		return c.JSON(http.StatusOK, cfg)
	})

	e.POST("/connect/token", func(c echo.Context) error {
		s.mu.Lock()
		ttl := s.faults.TokenTTLSeconds
		tok := "mock-lhdn-tok-" + uuid.NewString()
		s.tokens[tok] = time.Now().Add(time.Duration(ttl) * time.Second)
		s.mu.Unlock()
		return c.JSON(http.StatusOK, map[string]any{
			"access_token": tok,
			"token_type":   "Bearer",
			"expires_in":   ttl,
		})
	})

	e.POST("/api/v1.0/documentsubmissions/", s.handleSubmit)
	e.GET("/api/v1.0/documentsubmissions/:uid", s.handleStatus)
	e.GET("/api/v1.0/documents/recent", s.handleLookup)
	e.PUT("/api/v1.0/documents/state/:uuid/state", s.handleCancel)
	return e
}

func (s *Server) checkAuth(c echo.Context) bool {
	auth := c.Request().Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		return false
	}
	tok := strings.TrimPrefix(auth, "Bearer ")
	s.mu.Lock()
	exp, ok := s.tokens[tok]
	s.mu.Unlock()
	return ok && time.Now().Before(exp)
}

func (s *Server) checkFaults(c echo.Context) (ambiguousDrop bool, handled bool, err error) {
	s.mu.Lock()
	f := s.faults
	if time.Since(s.reqWindow) >= time.Minute {
		s.reqWindow = time.Now()
		s.reqCounter = 0
	}
	s.reqCounter++
	cnt := s.reqCounter
	if f.AmbiguousDropNext > 0 {
		s.faults.AmbiguousDropNext--
		ambiguousDrop = true
	}
	s.mu.Unlock()

	if f.LatencyMs > 0 {
		time.Sleep(time.Duration(f.LatencyMs) * time.Millisecond)
	}
	if f.OutageUntilUnix > 0 && time.Now().Unix() < f.OutageUntilUnix {
		return false, true, c.JSON(http.StatusServiceUnavailable, map[string]string{"error": "simulated LHDN outage"})
	}
	if cnt > f.RateLimitPerMin {
		c.Response().Header().Set("Retry-After", fmt.Sprintf("%d", f.RetryAfterSeconds))
		return false, true, c.JSON(http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
	}
	if f.ErrorRatePct > 0 && rand.Float64()*100 < f.ErrorRatePct {
		return false, true, c.JSON(http.StatusInternalServerError, map[string]string{"error": "simulated 5xx"})
	}
	return ambiguousDrop, false, nil
}

func (s *Server) handleSubmit(c echo.Context) error {
	if !s.checkAuth(c) {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "invalid or expired token"})
	}
	ambiguousDrop, handled, err := s.checkFaults(c)
	if handled {
		return err
	}

	var req lhdn.SubmitRequest
	if err := c.Bind(&req); err != nil || len(req.Documents) == 0 {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid documentsubmissions payload"})
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	uid := "SUB-" + uuid.NewString()
	now := time.Now()
	readyAt := now.Add(time.Duration(s.faults.SlowValidationSec) * time.Second)

	var accepted []lhdn.AcceptedDoc
	var rejected []lhdn.RejectedDoc
	var summaries []lhdn.DocumentSummary

	for _, d := range req.Documents {
		if existingUID, dup := s.byCode[d.CodeNumber]; dup {
			errPayload, _ := json.Marshal(map[string]any{"code": "LHDN_DUPLICATE", "message": "duplicate document code " + existingUID})
			rejected = append(rejected, lhdn.RejectedDoc{CodeNumber: d.CodeNumber, Error: errPayload})
			continue
		}
		rawBytes, err := base64.StdEncoding.DecodeString(d.Document)
		if err != nil {
			errPayload, _ := json.Marshal(map[string]any{"code": "LHDN_SCHEMA_ERROR", "message": "invalid base64 document"})
			rejected = append(rejected, lhdn.RejectedDoc{CodeNumber: d.CodeNumber, Error: errPayload})
			continue
		}
		docUUID := uuid.NewString()
		longID := "MYINVOIS-" + docUUID[:12]
		s.byCode[d.CodeNumber] = uid
		accepted = append(accepted, lhdn.AcceptedDoc{UUID: docUUID, CodeNumber: d.CodeNumber})

		// Async validation evaluation
		sum := lhdn.DocumentSummary{UUID: docUUID, LongID: longID, CodeNumber: d.CodeNumber, Status: "Valid"}
		text := string(rawBytes)
		switch {
		case s.faults.ForceUnknownCode || strings.Contains(text, "UNKNOWN_CODE_TRIGGER"):
			sum.Status = "Invalid"
			sum.ValidationErrors = []lhdn.DocumentStatusError{{Code: "MYINVOIS_SPEC_2099_UNRECOGNIZED", Message: "unrecognized regulatory field error", Target: "Invoice"}}
		case strings.Contains(text, "REJECT_TIN") || strings.Contains(text, "9999999999"):
			sum.Status = "Invalid"
			sum.ValidationErrors = []lhdn.DocumentStatusError{{Code: "LHDN_TIN_REJECTED", Message: "tax authority rejected TIN", Target: "customer.tin"}}
		}
		summaries = append(summaries, sum)
	}

	s.submissions[uid] = &storedSub{
		uid:          uid,
		createdAt:    now,
		readyAt:      readyAt,
		docs:         req.Documents,
		outcomes:     summaries,
		cancelledMap: make(map[string]bool),
	}

	// Fault mode: process the submission, then drop the TCP connection without responding (Chaos C3).
	if ambiguousDrop {
		if conn, _, hijackErr := c.Response().Hijack(); hijackErr == nil {
			_ = conn.Close()
			return nil
		}
		return c.NoContent(http.StatusBadGateway)
	}

	return c.JSON(http.StatusAccepted, lhdn.SubmitResponse{
		SubmissionUID:     uid,
		AcceptedDocuments: accepted,
		RejectedDocuments: rejected,
	})
}

func (s *Server) handleStatus(c echo.Context) error {
	if !s.checkAuth(c) {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	uid := c.Param("uid")
	s.mu.Lock()
	sub, ok := s.submissions[uid]
	s.mu.Unlock()
	if !ok {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "submission not found"})
	}
	if time.Now().Before(sub.readyAt) {
		inProg := make([]lhdn.DocumentSummary, len(sub.outcomes))
		for i, o := range sub.outcomes {
			inProg[i] = lhdn.DocumentSummary{UUID: o.UUID, CodeNumber: o.CodeNumber, Status: "InProgress"}
		}
		return c.JSON(http.StatusOK, lhdn.SubmissionStatusResponse{
			SubmissionUID:   uid,
			OverallStatus:   "InProgress",
			DocumentSummary: inProg,
		})
	}
	overall := "Valid"
	for _, o := range sub.outcomes {
		if o.Status == "Invalid" {
			overall = "PartiallyValid"
			break
		}
	}
	return c.JSON(http.StatusOK, lhdn.SubmissionStatusResponse{
		SubmissionUID:   uid,
		OverallStatus:   overall,
		DocumentSummary: sub.outcomes,
	})
}

func (s *Server) handleLookup(c echo.Context) error {
	if !s.checkAuth(c) {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	code := c.QueryParam("codeNumber")
	s.mu.Lock()
	uid, found := s.byCode[code]
	s.mu.Unlock()
	return c.JSON(http.StatusOK, map[string]any{"found": found, "submissionUid": uid})
}

func (s *Server) handleCancel(c echo.Context) error {
	if !s.checkAuth(c) {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	docUUID := c.Param("uuid")
	s.mu.Lock()
	for _, sub := range s.submissions {
		for i := range sub.outcomes {
			if sub.outcomes[i].UUID == docUUID {
				sub.cancelledMap[docUUID] = true
				sub.outcomes[i].Status = "Cancelled"
				s.mu.Unlock()
				return c.JSON(http.StatusOK, map[string]string{"uuid": docUUID, "status": "Cancelled"})
			}
		}
	}
	s.mu.Unlock()
	return c.JSON(http.StatusNotFound, map[string]string{"error": "document not found"})
}
