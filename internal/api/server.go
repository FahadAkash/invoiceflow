package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hibiken/asynq"
	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"invoiceflow/internal/auth"
	"invoiceflow/internal/config"
	"invoiceflow/internal/domain"
	"invoiceflow/internal/ingest"
	"invoiceflow/internal/iq"
	"invoiceflow/internal/lhdn"
	"invoiceflow/internal/obs"
	"invoiceflow/internal/queue"
	"invoiceflow/internal/rules"
	"invoiceflow/internal/store"
	"invoiceflow/internal/store/objectstore"
	"invoiceflow/internal/ubl"
)

type Deps struct {
	Cfg      config.Config
	Repo     store.Repository
	Objects  objectstore.ObjectStore
	Queue    queue.Enqueuer
	Ingest   *ingest.Service
	Rules    *rules.Handler
	LHDN     lhdn.Client
	AuthSrc  lhdn.TokenSource
	Circuit  lhdn.CircuitBreaker
	IQ       *iq.Service
	Metrics  *obs.Metrics
	AsynqIns *asynq.Inspector
}

type Server struct {
	d Deps
}

func NewServer(d Deps) *echo.Echo {
	s := &Server{d: d}
	e := echo.New()
	e.HideBanner = true
	e.Use(middleware.Recover())
	e.Use(middleware.CORS())
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			tid := c.Request().Header.Get("X-Trace-Id")
			if tid == "" {
				tid = obs.NewTraceID()
			}
			c.Response().Header().Set("X-Trace-Id", tid)
			return next(c)
		}
	})

	e.GET("/healthz", func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]any{"status": "ok", "mockLhdn": true, "syntheticData": true})
	})
	e.GET("/metrics", echo.WrapHandler(promhttp.Handler()))

	v1 := e.Group("/api/v1")
	v1.POST("/auth/token", s.handleIssueToken)

	authed := v1.Group("", auth.JWTMiddleware(d.Cfg.JWTSecret))
	authed.GET("/overview", s.handleOverview, auth.RequireCapability(auth.CapViewInvoice))

	// Ingestion
	authed.POST("/invoices:batch", s.handleIngestBatch, auth.RequireCapability(auth.CapIngestCorrect))
	authed.POST("/invoices", s.handleIngestOne, auth.RequireCapability(auth.CapIngestCorrect))

	// Invoices & Documents
	authed.GET("/invoices", s.handleListInvoices, auth.RequireCapability(auth.CapViewInvoice))
	authed.GET("/invoices/:id", s.handleGetInvoice, auth.RequireCapability(auth.CapViewInvoice))
	authed.GET("/invoices/:id/timeline", s.handleGetTimeline, auth.RequireCapability(auth.CapAuditVerify))
	authed.GET("/invoices/:id/document", s.handleGetDocument, auth.RequireCapability(auth.CapAuditVerify))
	authed.GET("/invoices/:id/pdf", s.handleGetPDF, auth.RequireCapability(auth.CapViewInvoice))

	// Corrections, Versions, Cancellations, Credit Notes
	authed.PATCH("/invoices/:id/canonical", s.handlePatchCanonical, auth.RequireCapability(auth.CapIngestCorrect))
	authed.POST("/invoices/:id/versions", s.handleCreateVersion, auth.RequireCapability(auth.CapIngestCorrect))
	authed.POST("/invoices/:id/cancel", s.handleCancelInvoice, auth.RequireCapability(auth.CapIngestCorrect))
	authed.POST("/credit-notes", s.handleCreateCreditNote, auth.RequireCapability(auth.CapIngestCorrect))

	// Batches, Exports, Customer Service
	authed.GET("/batches/:id", s.handleGetBatch, auth.RequireCapability(auth.CapViewInvoice))
	authed.GET("/exports/invoices.csv", s.handleExportCSV, auth.RequireCapability(auth.CapIngestCorrect))
	authed.GET("/customers/:id/invoices", s.handleCustomerInvoices, auth.RequireCapability(auth.CapViewInvoice))

	// Operations & SSE
	authed.GET("/ops/queues", s.handleOpsQueues, auth.RequireCapability(auth.CapOpsReplay))
	authed.GET("/ops/throughput", s.handleOpsThroughput, auth.RequireCapability(auth.CapOpsReplay))
	authed.GET("/ops/lhdn", s.handleOpsLHDN, auth.RequireCapability(auth.CapOpsReplay))
	authed.POST("/ops/dead-letter/:taskId:retry", s.handleDeadLetterRetry, auth.RequireCapability(auth.CapOpsReplay))
	authed.GET("/ops/stream", s.handleOpsStream, auth.RequireCapability(auth.CapOpsReplay))

	// Admin: Rule Sets, Webhooks, Users
	authed.GET("/rule-sets", s.handleListRuleSets, auth.RequireCapability(auth.CapAdminConfig))
	authed.POST("/rule-sets", s.handleCreateOrActivateRuleSet, auth.RequireCapability(auth.CapAdminConfig))
	authed.GET("/webhook-endpoints", s.handleListWebhooks, auth.RequireCapability(auth.CapAdminConfig))
	authed.POST("/webhook-endpoints", s.handleCreateWebhook, auth.RequireCapability(auth.CapAdminConfig))
	authed.GET("/users", s.handleListUsers, auth.RequireCapability(auth.CapAdminConfig))
	authed.POST("/users", s.handleSaveUser, auth.RequireCapability(auth.CapAdminConfig))

	// InvoiceIQ AI Layer
	authed.POST("/invoices/:id/investigations", s.handleRequestInvestigation, auth.RequireCapability(auth.CapRequestAI))
	authed.GET("/investigations/:id", s.handleGetInvestigation, auth.RequireCapability(auth.CapViewInvoice))
	authed.POST("/investigations/:id/feedback", s.handleInvestigationFeedback, auth.RequireCapability(auth.CapRequestAI))
	authed.GET("/ai/patterns", s.handleListPatterns, auth.RequireCapability(auth.CapRequestAI))
	authed.POST("/ai/patterns/:id/status", s.handlePatternStatus, auth.RequireCapability(auth.CapRequestAI))

	// Audit verification
	authed.GET("/audit/verify", s.handleAuditVerify, auth.RequireCapability(auth.CapAuditVerify))

	return e
}

func traceID(c echo.Context) string {
	return c.Response().Header().Get("X-Trace-Id")
}

func claims(c echo.Context) *auth.Claims {
	return auth.GetClaims(c)
}

func (s *Server) handleIssueToken(c echo.Context) error {
	var req struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if err := c.Bind(&req); err != nil || req.Email == "" {
		return c.JSON(http.StatusBadRequest, domain.NewProblem(http.StatusBadRequest, "INVALID_REQUEST", "Invalid request", "email is required", traceID(c)))
	}
	u, err := s.d.Repo.GetUserByEmail(c.Request().Context(), req.Email)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, domain.NewProblem(http.StatusInternalServerError, "INTERNAL", "Internal error", err.Error(), traceID(c)))
	}
	role := req.Role
	var entityIDs []string
	if u != nil && u.Active {
		role = u.Role
		entityIDs = u.EntityIDs
	} else {
		if role == "" {
			role = auth.RoleFinance
		}
		ents, _ := s.d.Repo.ListActiveEntities(c.Request().Context())
		for _, ent := range ents {
			entityIDs = append(entityIDs, ent.ID)
		}
	}
	tok, err := auth.IssueToken(s.d.Cfg.JWTSecret, s.d.Cfg.JWTIssuer, req.Email, role, entityIDs, 8*time.Hour)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, domain.NewProblem(http.StatusInternalServerError, "TOKEN_ERROR", "Token error", err.Error(), traceID(c)))
	}
	return c.JSON(http.StatusOK, map[string]any{
		"accessToken": tok,
		"tokenType":   "Bearer",
		"email":       req.Email,
		"role":        strings.ToUpper(role),
		"entityIds":   entityIDs,
	})
}

func (s *Server) handleOverview(c echo.Context) error {
	counts, err := s.d.Repo.InvoiceStatusCounts(c.Request().Context(), claims(c).EntityIDs)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, domain.NewProblem(http.StatusInternalServerError, "INTERNAL", "Error", err.Error(), traceID(c)))
	}
	total := 0
	for _, n := range counts {
		total += n
	}
	accepted := counts[string(domain.StatusAccepted)]
	rate := 0.0
	if total > 0 {
		rate = float64(accepted) / float64(total) * 100.0
	}
	return c.JSON(http.StatusOK, map[string]any{
		"total":          total,
		"acceptanceRate": rate,
		"countsByStatus": counts,
		"disclaimer":     "Mock LHDN & synthetic demo data only",
	})
}

func (s *Server) handleIngestBatch(c echo.Context) error {
	raw, err := io.ReadAll(c.Request().Body)
	if err != nil {
		return c.JSON(http.StatusBadRequest, domain.NewProblem(http.StatusBadRequest, "READ_ERROR", "Read error", err.Error(), traceID(c)))
	}
	var req ingest.BatchRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return c.JSON(http.StatusBadRequest, domain.NewProblem(http.StatusBadRequest, "INVALID_JSON", "Invalid JSON", err.Error(), traceID(c)))
	}
	idemKey := c.Request().Header.Get("Idempotency-Key")
	code, resp, err := s.d.Ingest.IngestBatch(c.Request().Context(), idemKey, raw, req)
	if err != nil {
		if err == ingest.ErrIdempotencyMismatch {
			return c.JSON(http.StatusUnprocessableEntity, domain.ValidationProblem("IDEMPOTENCY_MISMATCH", err.Error(), traceID(c)))
		}
		return c.JSON(code, domain.NewProblem(code, "INGEST_ERROR", "Ingestion error", err.Error(), traceID(c)))
	}
	return c.JSON(code, resp)
}

func (s *Server) handleIngestOne(c echo.Context) error {
	raw, err := io.ReadAll(c.Request().Body)
	if err != nil {
		return c.JSON(http.StatusBadRequest, domain.NewProblem(http.StatusBadRequest, "READ_ERROR", "Read error", err.Error(), traceID(c)))
	}
	var one struct {
		EntityID     string              `json:"entityId"`
		SourceSystem string              `json:"sourceSystem"`
		BatchRef     string              `json:"batchRef"`
		DocumentType domain.DocumentType `json:"documentType"`
		TxnID        string              `json:"txnId"`
		Payload      json.RawMessage     `json:"payload"`
	}
	if err := json.Unmarshal(raw, &one); err != nil {
		return c.JSON(http.StatusBadRequest, domain.NewProblem(http.StatusBadRequest, "INVALID_JSON", "Invalid JSON", err.Error(), traceID(c)))
	}
	if one.BatchRef == "" {
		one.BatchRef = "SINGLE-" + one.TxnID
	}
	req := ingest.BatchRequest{
		EntityID:     one.EntityID,
		SourceSystem: one.SourceSystem,
		BatchRef:     one.BatchRef,
		DocumentType: one.DocumentType,
		Records:      []ingest.BatchRecord{{TxnID: one.TxnID, Payload: one.Payload}},
	}
	code, resp, err := s.d.Ingest.IngestBatch(c.Request().Context(), c.Request().Header.Get("Idempotency-Key"), raw, req)
	if err != nil {
		return c.JSON(code, domain.NewProblem(code, "INGEST_ERROR", "Ingestion error", err.Error(), traceID(c)))
	}
	return c.JSON(code, resp)
}

func (s *Server) handleListInvoices(c echo.Context) error {
	limit, _ := strconv.Atoi(c.QueryParam("limit"))
	f := store.InvoiceFilter{
		EntityIDs:     claims(c).EntityIDs,
		Status:        c.QueryParam("status"),
		CustomerID:    c.QueryParam("customer"),
		InvoiceNumber: c.QueryParam("invoiceNumber"),
		LHDNUUID:      c.QueryParam("lhdnId"),
		BatchID:       c.QueryParam("batch"),
		Cursor:        c.QueryParam("cursor"),
		Limit:         limit,
	}
	list, next, err := s.d.Repo.ListInvoices(c.Request().Context(), f)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, domain.NewProblem(http.StatusInternalServerError, "INTERNAL", "Error", err.Error(), traceID(c)))
	}
	role := claims(c).Role
	for i := range list {
		list[i] = auth.MaskInvoiceForRole(role, list[i])
	}
	return c.JSON(http.StatusOK, map[string]any{"items": list, "nextCursor": next})
}

func (s *Server) handleGetInvoice(c echo.Context) error {
	inv, err := s.d.Repo.GetInvoice(c.Request().Context(), c.Param("id"), claims(c).EntityIDs)
	if err != nil {
		return c.JSON(http.StatusNotFound, domain.NotFoundProblem("invoice not found", traceID(c)))
	}
	errs, _ := s.d.Repo.GetValidationErrors(c.Request().Context(), inv.ID)
	inv = auth.MaskInvoiceForRole(claims(c).Role, inv)
	return c.JSON(http.StatusOK, map[string]any{"invoice": inv, "errors": errs})
}

func (s *Server) handleGetTimeline(c echo.Context) error {
	inv, err := s.d.Repo.GetInvoice(c.Request().Context(), c.Param("id"), claims(c).EntityIDs)
	if err != nil {
		return c.JSON(http.StatusNotFound, domain.NotFoundProblem("invoice not found", traceID(c)))
	}
	events, err := s.d.Repo.GetAuditTimeline(c.Request().Context(), inv.ID)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, domain.NewProblem(http.StatusInternalServerError, "INTERNAL", "Error", err.Error(), traceID(c)))
	}
	ver, _ := s.d.Repo.VerifyAuditScope(c.Request().Context(), inv.ID, claims(c).EntityIDs)
	return c.JSON(http.StatusOK, map[string]any{"events": events, "chainVerification": ver})
}

func (s *Server) handleGetDocument(c echo.Context) error {
	inv, err := s.d.Repo.GetInvoice(c.Request().Context(), c.Param("id"), claims(c).EntityIDs)
	if err != nil || inv.UBLObjectKey == "" {
		return c.JSON(http.StatusNotFound, domain.NotFoundProblem("UBL document not yet generated", traceID(c)))
	}
	key := inv.UBLObjectKey
	contentType := "application/json"
	if strings.Contains(c.Request().Header.Get("Accept"), "xml") {
		key = strings.TrimSuffix(key, ".json") + ".xml"
		contentType = "application/xml"
	}
	data, err := s.d.Objects.Get(c.Request().Context(), key)
	if err != nil {
		return c.JSON(http.StatusNotFound, domain.NotFoundProblem("document object not found", traceID(c)))
	}
	return c.Blob(http.StatusOK, contentType, data)
}

func (s *Server) handleGetPDF(c echo.Context) error {
	inv, err := s.d.Repo.GetInvoice(c.Request().Context(), c.Param("id"), claims(c).EntityIDs)
	if err != nil || inv.PDFStatus != "DONE" || inv.PDFObjectKey == "" {
		return c.JSON(http.StatusNotFound, domain.NotFoundProblem("PDF not ready", traceID(c)))
	}
	data, err := s.d.Objects.Get(c.Request().Context(), inv.PDFObjectKey)
	if err != nil {
		return c.JSON(http.StatusNotFound, domain.NotFoundProblem("PDF object missing", traceID(c)))
	}
	c.Response().Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s.pdf"`, inv.InvoiceNumber))
	return c.Blob(http.StatusOK, "application/pdf", data)
}

func (s *Server) handlePatchCanonical(c echo.Context) error {
	inv, err := s.d.Repo.GetInvoice(c.Request().Context(), c.Param("id"), claims(c).EntityIDs)
	if err != nil {
		return c.JSON(http.StatusNotFound, domain.NotFoundProblem("invoice not found", traceID(c)))
	}
	if inv.Status != domain.StatusValidationFailed && inv.Status != domain.StatusTransformFailed {
		return c.JSON(http.StatusConflict, domain.ConflictProblem("INVALID_STATUS", "canonical edits only allowed on VALIDATION_FAILED or TRANSFORM_FAILED", traceID(c)))
	}
	var body struct {
		Reason    string                   `json:"reason"`
		Canonical *domain.CanonicalInvoice `json:"canonical"`
		Patch     *struct {
			FieldPath string `json:"fieldPath"`
			NewValue  string `json:"newValue"`
		} `json:"patch"`
	}
	if err := c.Bind(&body); err != nil {
		return c.JSON(http.StatusBadRequest, domain.NewProblem(http.StatusBadRequest, "INVALID_JSON", "Invalid JSON", err.Error(), traceID(c)))
	}
	if strings.TrimSpace(body.Reason) == "" {
		return c.JSON(http.StatusBadRequest, domain.ValidationProblem("REASON_REQUIRED", "mutation reason is required for auditability", traceID(c)))
	}

	var updated domain.CanonicalInvoice
	if body.Canonical != nil {
		updated = *body.Canonical
	} else if body.Patch != nil && inv.Canonical != nil {
		var perr error
		updated, perr = rules.ApplyPatch(*inv.Canonical, body.Patch.FieldPath, body.Patch.NewValue)
		if perr != nil {
			return c.JSON(http.StatusBadRequest, domain.ValidationProblem("INVALID_PATCH", perr.Error(), traceID(c)))
		}
	} else {
		return c.JSON(http.StatusBadRequest, domain.ValidationProblem("MISSING_CORRECTION", "provide canonical or patch", traceID(c)))
	}

	if inv.Status == domain.StatusTransformFailed {
		if err := s.d.Repo.Transition(c.Request().Context(), store.TransitionParams{
			InvoiceID: inv.ID, From: domain.StatusTransformFailed, To: domain.StatusReceived,
			Actor: claims(c).Email, EventType: "OPERATOR_CORRECTED", TraceID: traceID(c),
			Reason: body.Reason, Canonical: &updated,
		}); err != nil {
			return c.JSON(http.StatusConflict, domain.ConflictProblem("STALE", err.Error(), traceID(c)))
		}
		if s.d.Queue != nil {
			_ = s.d.Queue.EnqueueInvoice(c.Request().Context(), queue.TypeTransform, "core", inv.ID)
		}
		return c.JSON(http.StatusOK, map[string]any{"status": "RECEIVED", "requeued": true})
	}

	// Evaluate immediately via deterministic rule engine.
	def, err := s.d.Rules.RefreshActiveRuleSet(c.Request().Context())
	if err != nil {
		return c.JSON(http.StatusInternalServerError, domain.NewProblem(http.StatusInternalServerError, "RULE_ERROR", "Rule load failed", err.Error(), traceID(c)))
	}
	errs := s.d.Rules.Engine.Evaluate(c.Request().Context(), def, inv.EntityID, inv.ID, updated, s.d.Repo)
	target := domain.StatusValidated
	evType := "OPERATOR_CORRECTED_VALIDATED"
	if len(errs) > 0 {
		target = domain.StatusValidationFailed
		evType = "OPERATOR_CORRECTED_FAILED"
	}
	if err := s.d.Repo.Transition(c.Request().Context(), store.TransitionParams{
		InvoiceID: inv.ID, From: domain.StatusValidationFailed, To: target,
		Actor: claims(c).Email, EventType: evType, TraceID: traceID(c),
		Reason: body.Reason, Canonical: &updated, RuleSetVersion: def.Version, Errors: errs,
	}); err != nil {
		return c.JSON(http.StatusConflict, domain.ConflictProblem("STALE", err.Error(), traceID(c)))
	}
	if target == domain.StatusValidated {
		if s.d.Queue != nil {
			_ = s.d.Queue.EnqueueInvoice(c.Request().Context(), queue.TypeBuild, "core", inv.ID)
		} else {
			_, _ = ubl.Build(updated)
		}
	}
	return c.JSON(http.StatusOK, map[string]any{"status": target, "errors": errs})
}

func (s *Server) handleCreateVersion(c echo.Context) error {
	inv, err := s.d.Repo.GetInvoice(c.Request().Context(), c.Param("id"), claims(c).EntityIDs)
	if err != nil {
		return c.JSON(http.StatusNotFound, domain.NotFoundProblem("invoice not found", traceID(c)))
	}
	var body struct {
		Reason    string                   `json:"reason"`
		Canonical *domain.CanonicalInvoice `json:"canonical"`
	}
	if err := c.Bind(&body); err != nil || strings.TrimSpace(body.Reason) == "" {
		return c.JSON(http.StatusBadRequest, domain.ValidationProblem("REASON_REQUIRED", "reason and corrections are required", traceID(c)))
	}
	canon := domain.CanonicalInvoice{}
	if body.Canonical != nil {
		canon = *body.Canonical
	} else if inv.Canonical != nil {
		canon = *inv.Canonical
	}
	newInv, err := s.d.Repo.CreateInvoiceVersion(c.Request().Context(), inv.ID, canon, claims(c).Email, body.Reason, traceID(c))
	if err != nil {
		return c.JSON(http.StatusConflict, domain.ConflictProblem("VERSION_ERROR", err.Error(), traceID(c)))
	}
	if s.d.Queue != nil {
		_ = s.d.Queue.EnqueueInvoice(c.Request().Context(), queue.TypeTransform, "core", newInv.ID)
	}
	return c.JSON(http.StatusCreated, newInv)
}

func (s *Server) handleCancelInvoice(c echo.Context) error {
	inv, err := s.d.Repo.GetInvoice(c.Request().Context(), c.Param("id"), claims(c).EntityIDs)
	if err != nil {
		return c.JSON(http.StatusNotFound, domain.NotFoundProblem("invoice not found", traceID(c)))
	}
	var body struct {
		Reason string `json:"reason"`
	}
	_ = c.Bind(&body)
	if strings.TrimSpace(body.Reason) == "" {
		return c.JSON(http.StatusBadRequest, domain.ValidationProblem("REASON_REQUIRED", "cancellation reason is required", traceID(c)))
	}
	if inv.Status != domain.StatusValidationFailed && inv.Status != domain.StatusAccepted {
		return c.JSON(http.StatusConflict, domain.ConflictProblem("CANCEL_UNSUPPORTED", "only VALIDATION_FAILED or ACCEPTED invoices can be cancelled", traceID(c)))
	}
	if inv.Status == domain.StatusAccepted && inv.LHDNDocumentUUID != "" && s.d.LHDN != nil && s.d.AuthSrc != nil {
		tok, err := s.d.AuthSrc.Token(c.Request().Context(), inv.EntityID)
		if err != nil {
			return c.JSON(http.StatusBadGateway, domain.NewProblem(http.StatusBadGateway, "LHDN_AUTH_ERROR", "LHDN auth failed", err.Error(), traceID(c)))
		}
		if err := s.d.LHDN.CancelDocument(c.Request().Context(), tok, inv.LHDNDocumentUUID, body.Reason); err != nil {
			return c.JSON(http.StatusBadGateway, domain.NewProblem(http.StatusBadGateway, "LHDN_CANCEL_ERROR", "LHDN cancellation failed", err.Error(), traceID(c)))
		}
	}
	outboxPayload, _ := json.Marshal(map[string]any{
		"eventId":    "evt_" + inv.ID + "_cancel",
		"type":       "invoice.cancelled",
		"occurredAt": time.Now().UTC().Format(time.RFC3339),
		"invoice":    map[string]any{"id": inv.ID, "invoiceNumber": inv.InvoiceNumber, "status": domain.StatusCancelled},
	})
	if err := s.d.Repo.Transition(c.Request().Context(), store.TransitionParams{
		InvoiceID: inv.ID, From: inv.Status, To: domain.StatusCancelled,
		Actor: claims(c).Email, EventType: "CANCELLED", TraceID: traceID(c),
		Reason: body.Reason, OutboxTopic: "invoice.cancelled", OutboxPayload: outboxPayload,
	}); err != nil {
		return c.JSON(http.StatusConflict, domain.ConflictProblem("STALE", err.Error(), traceID(c)))
	}
	return c.JSON(http.StatusOK, map[string]any{"id": inv.ID, "status": domain.StatusCancelled})
}

func (s *Server) handleCreateCreditNote(c echo.Context) error {
	var body struct {
		OriginalInvoiceID string                   `json:"originalInvoiceId"`
		InvoiceNumber     string                   `json:"invoiceNumber"`
		Reason            string                   `json:"reason"`
		Canonical         *domain.CanonicalInvoice `json:"canonical"`
	}
	if err := c.Bind(&body); err != nil || body.OriginalInvoiceID == "" || strings.TrimSpace(body.Reason) == "" {
		return c.JSON(http.StatusBadRequest, domain.ValidationProblem("INVALID_REQUEST", "originalInvoiceId and reason are required", traceID(c)))
	}
	orig, err := s.d.Repo.GetInvoice(c.Request().Context(), body.OriginalInvoiceID, claims(c).EntityIDs)
	if err != nil {
		return c.JSON(http.StatusNotFound, domain.NotFoundProblem("original invoice not found", traceID(c)))
	}
	var cn domain.CanonicalInvoice
	if body.Canonical != nil {
		cn = *body.Canonical
	} else if orig.Canonical != nil {
		cn = *orig.Canonical
	}
	cn.DocumentType = domain.DocTypeCreditNote
	cn.OriginalInvoiceID = orig.ID
	if body.InvoiceNumber != "" {
		cn.InvoiceNumber = body.InvoiceNumber
	} else {
		cn.InvoiceNumber = orig.InvoiceNumber + "-CN"
	}
	created, err := s.d.Repo.CreateCreditNote(c.Request().Context(), orig.ID, cn, claims(c).Email, body.Reason, traceID(c))
	if err != nil {
		return c.JSON(http.StatusConflict, domain.ConflictProblem("CREDIT_NOTE_ERROR", err.Error(), traceID(c)))
	}
	if s.d.Queue != nil {
		_ = s.d.Queue.EnqueueInvoice(c.Request().Context(), queue.TypeValidate, "core", created.ID)
	}
	return c.JSON(http.StatusCreated, created)
}

func (s *Server) handleGetBatch(c echo.Context) error {
	b, counts, err := s.d.Repo.GetBatch(c.Request().Context(), c.Param("id"), claims(c).EntityIDs)
	if err != nil {
		return c.JSON(http.StatusNotFound, domain.NotFoundProblem("batch not found", traceID(c)))
	}
	return c.JSON(http.StatusOK, map[string]any{"batch": b, "countsByStatus": counts})
}

func (s *Server) handleExportCSV(c echo.Context) error {
	list, _, err := s.d.Repo.ListInvoices(c.Request().Context(), store.InvoiceFilter{
		EntityIDs:     claims(c).EntityIDs,
		Status:        c.QueryParam("status"),
		CustomerID:    c.QueryParam("customer"),
		InvoiceNumber: c.QueryParam("invoiceNumber"),
		Limit:         200,
	})
	if err != nil {
		return c.JSON(http.StatusInternalServerError, domain.NewProblem(http.StatusInternalServerError, "INTERNAL", "Error", err.Error(), traceID(c)))
	}
	c.Response().Header().Set("Content-Type", "text/csv")
	c.Response().Header().Set("Content-Disposition", `attachment; filename="invoices.csv"`)
	c.Response().WriteHeader(http.StatusOK)
	w := csv.NewWriter(c.Response())
	_ = w.Write([]string{"id", "invoice_number", "document_type", "status", "source_system", "source_txn_id", "lhdn_document_uuid", "pdf_status", "gross_total", "currency", "updated_at"})
	for _, inv := range list {
		gross, curr := "", ""
		if inv.Canonical != nil {
			gross, curr = inv.Canonical.Totals.Gross, inv.Canonical.Currency
		}
		_ = w.Write([]string{inv.ID, inv.InvoiceNumber, string(inv.DocumentType), string(inv.Status), inv.SourceSystem, inv.SourceTxnID, inv.LHDNDocumentUUID, inv.PDFStatus, gross, curr, inv.UpdatedAt.Format(time.RFC3339)})
	}
	w.Flush()
	return nil
}

func (s *Server) handleCustomerInvoices(c echo.Context) error {
	items, err := s.d.Repo.ListCustomerInvoices(c.Request().Context(), c.QueryParam("entityId"), c.Param("id"), claims(c).EntityIDs)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, domain.NewProblem(http.StatusInternalServerError, "INTERNAL", "Error", err.Error(), traceID(c)))
	}
	return c.JSON(http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleOpsQueues(c echo.Context) error {
	queues := make([]map[string]any, 0)
	if s.d.AsynqIns != nil {
		for qName, weight := range queue.Weights {
			info, err := s.d.AsynqIns.GetQueueInfo(qName)
			if err == nil && info != nil {
				queues = append(queues, map[string]any{
					"queue": qName, "weight": weight, "pending": info.Pending, "active": info.Active,
					"scheduled": info.Scheduled, "retry": info.Retry, "archived": info.Archived,
				})
				continue
			}
			queues = append(queues, map[string]any{"queue": qName, "weight": weight, "pending": 0, "active": 0, "archived": 0})
		}
	} else {
		for qName, weight := range queue.Weights {
			queues = append(queues, map[string]any{"queue": qName, "weight": weight, "pending": 0, "active": 0, "archived": 0})
		}
	}
	return c.JSON(http.StatusOK, map[string]any{"queues": queues})
}

func (s *Server) handleOpsThroughput(c echo.Context) error {
	counts, _ := s.d.Repo.InvoiceStatusCounts(c.Request().Context(), claims(c).EntityIDs)
	return c.JSON(http.StatusOK, map[string]any{
		"timestamp":      time.Now().UTC().Format(time.RFC3339),
		"countsByStatus": counts,
	})
}

func (s *Server) handleOpsLHDN(c echo.Context) error {
	stateLabel := "CLOSED"
	stateVal := 0
	if s.d.Circuit != nil {
		for _, eid := range claims(c).EntityIDs {
			stateVal = s.d.Circuit.State(c.Request().Context(), eid)
			if stateVal == lhdn.CircuitOpen {
				stateLabel = "OPEN"
			} else if stateVal == lhdn.CircuitHalfOpen {
				stateLabel = "HALF_OPEN"
			}
			break
		}
	}
	return c.JSON(http.StatusOK, map[string]any{
		"circuitState":     stateLabel,
		"circuitStateCode": stateVal,
		"rateLimitPerMin":  s.d.Cfg.SubmitRatePerMin,
		"mode":             "MOCK_LHDN",
	})
}

func (s *Server) handleDeadLetterRetry(c echo.Context) error {
	taskID := c.Param("taskId")
	qName := c.QueryParam("queue")
	if qName == "" {
		qName = "submit"
	}
	var body struct {
		Reason string `json:"reason"`
	}
	_ = c.Bind(&body)
	if strings.TrimSpace(body.Reason) == "" {
		return c.JSON(http.StatusBadRequest, domain.ValidationProblem("REASON_REQUIRED", "replay reason is required for auditability", traceID(c)))
	}
	if s.d.AsynqIns != nil {
		if err := s.d.AsynqIns.RunTask(qName, taskID); err != nil {
			return c.JSON(http.StatusNotFound, domain.NotFoundProblem("dead-letter task not found: "+err.Error(), traceID(c)))
		}
	}
	return c.JSON(http.StatusOK, map[string]any{"replayed": taskID, "queue": qName, "actor": claims(c).Email, "reason": body.Reason})
}

func (s *Server) handleOpsStream(c echo.Context) error {
	c.Response().Header().Set(echo.HeaderContentType, "text/event-stream")
	c.Response().Header().Set(echo.HeaderCacheControl, "no-cache")
	c.Response().Header().Set("Connection", "keep-alive")
	c.Response().WriteHeader(http.StatusOK)

	sendSnapshot := func() error {
		counts, _ := s.d.Repo.InvoiceStatusCounts(c.Request().Context(), claims(c).EntityIDs)
		payload, _ := json.Marshal(map[string]any{
			"timestamp":      time.Now().UTC().Format(time.RFC3339),
			"countsByStatus": counts,
		})
		if _, err := fmt.Fprintf(c.Response(), "event: ops\ndata: %s\n\n", payload); err != nil {
			return err
		}
		c.Response().Flush()
		return nil
	}

	if err := sendSnapshot(); err != nil {
		return nil
	}
	if c.QueryParam("once") == "true" {
		return nil
	}

	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.Request().Context().Done():
			return nil
		case <-ticker.C:
			if err := sendSnapshot(); err != nil {
				return nil
			}
		}
	}
}

func (s *Server) handleListRuleSets(c echo.Context) error {
	list, err := s.d.Repo.ListRuleSets(c.Request().Context())
	if err != nil {
		return c.JSON(http.StatusInternalServerError, domain.NewProblem(http.StatusInternalServerError, "INTERNAL", "Error", err.Error(), traceID(c)))
	}
	return c.JSON(http.StatusOK, map[string]any{"items": list})
}

func (s *Server) handleCreateOrActivateRuleSet(c echo.Context) error {
	var body struct {
		Action        string          `json:"action"` // draft | activate
		Version       string          `json:"version"`
		EffectiveFrom string          `json:"effectiveFrom"`
		Definition    json.RawMessage `json:"definition"`
		Fixtures      []rules.Fixture `json:"fixtures"`
		Reason        string          `json:"reason"`
	}
	if err := c.Bind(&body); err != nil || body.Version == "" {
		return c.JSON(http.StatusBadRequest, domain.ValidationProblem("INVALID_REQUEST", "version is required", traceID(c)))
	}
	if body.Action == "activate" {
		if strings.TrimSpace(body.Reason) == "" {
			return c.JSON(http.StatusBadRequest, domain.ValidationProblem("REASON_REQUIRED", "activation reason is required", traceID(c)))
		}
		list, _ := s.d.Repo.ListRuleSets(c.Request().Context())
		var rawDef json.RawMessage
		for _, rs := range list {
			if rs.Version == body.Version {
				rawDef = rs.Definition
				break
			}
		}
		if len(body.Definition) > 0 {
			rawDef = body.Definition
		}
		def, err := rules.ParseDefinition(rawDef)
		if err != nil {
			return c.JSON(http.StatusUnprocessableEntity, domain.ValidationProblem("RULE_PARSE_ERROR", err.Error(), traceID(c)))
		}
		entID := ""
		if len(claims(c).EntityIDs) > 0 {
			entID = claims(c).EntityIDs[0]
		}
		if err := s.d.Rules.Engine.ValidateActivationFixtures(c.Request().Context(), def, entID, body.Fixtures, s.d.Repo); err != nil {
			return c.JSON(http.StatusUnprocessableEntity, domain.ValidationProblem("FIXTURE_GATE_FAILED", err.Error(), traceID(c)))
		}
		if len(body.Definition) > 0 {
			_ = s.d.Repo.SaveRuleSet(c.Request().Context(), store.RuleSet{
				Version: body.Version, Status: "DRAFT", EffectiveFrom: defaultDate(body.EffectiveFrom),
				Definition: body.Definition, CreatedBy: claims(c).Email,
			})
		}
		if err := s.d.Repo.ActivateRuleSet(c.Request().Context(), body.Version, claims(c).Email, body.Reason); err != nil {
			return c.JSON(http.StatusNotFound, domain.NotFoundProblem(err.Error(), traceID(c)))
		}
		s.d.Rules.InvalidateCache()
		return c.JSON(http.StatusOK, map[string]any{"activated": body.Version})
	}

	rs := store.RuleSet{
		Version:       body.Version,
		Status:        "DRAFT",
		EffectiveFrom: defaultDate(body.EffectiveFrom),
		Definition:    body.Definition,
		CreatedBy:     claims(c).Email,
		CreatedAt:     time.Now().UTC(),
	}
	if err := s.d.Repo.SaveRuleSet(c.Request().Context(), rs); err != nil {
		return c.JSON(http.StatusInternalServerError, domain.NewProblem(http.StatusInternalServerError, "INTERNAL", "Error", err.Error(), traceID(c)))
	}
	return c.JSON(http.StatusCreated, rs)
}

func (s *Server) handleListWebhooks(c echo.Context) error {
	var all []store.WebhookEndpoint
	for _, eid := range claims(c).EntityIDs {
		list, err := s.d.Repo.ListWebhookEndpoints(c.Request().Context(), eid)
		if err == nil {
			all = append(all, list...)
		}
	}
	return c.JSON(http.StatusOK, map[string]any{"items": all})
}

func (s *Server) handleCreateWebhook(c echo.Context) error {
	var ep store.WebhookEndpoint
	if err := c.Bind(&ep); err != nil || ep.EntityID == "" || ep.URL == "" {
		return c.JSON(http.StatusBadRequest, domain.ValidationProblem("INVALID_REQUEST", "entityId and url are required", traceID(c)))
	}
	ep.Active = true
	saved, err := s.d.Repo.SaveWebhookEndpoint(c.Request().Context(), ep)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, domain.NewProblem(http.StatusInternalServerError, "INTERNAL", "Error", err.Error(), traceID(c)))
	}
	return c.JSON(http.StatusCreated, saved)
}

func (s *Server) handleListUsers(c echo.Context) error {
	users, err := s.d.Repo.ListUsers(c.Request().Context())
	if err != nil {
		return c.JSON(http.StatusInternalServerError, domain.NewProblem(http.StatusInternalServerError, "INTERNAL", "Error", err.Error(), traceID(c)))
	}
	return c.JSON(http.StatusOK, map[string]any{"items": users})
}

func (s *Server) handleSaveUser(c echo.Context) error {
	var u store.User
	if err := c.Bind(&u); err != nil || u.Email == "" || u.Role == "" {
		return c.JSON(http.StatusBadRequest, domain.ValidationProblem("INVALID_REQUEST", "email and role are required", traceID(c)))
	}
	saved, err := s.d.Repo.SaveUser(c.Request().Context(), u)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, domain.NewProblem(http.StatusInternalServerError, "INTERNAL", "Error", err.Error(), traceID(c)))
	}
	return c.JSON(http.StatusCreated, saved)
}

func (s *Server) handleRequestInvestigation(c echo.Context) error {
	if _, err := s.d.Repo.GetInvoice(c.Request().Context(), c.Param("id"), claims(c).EntityIDs); err != nil {
		return c.JSON(http.StatusNotFound, domain.NotFoundProblem("invoice not found", traceID(c)))
	}
	inv, err := s.d.IQ.InvestigateInvoice(c.Request().Context(), c.Param("id"), "MANUAL", claims(c).Email)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, domain.NewProblem(http.StatusInternalServerError, "IQ_ERROR", "Investigation error", err.Error(), traceID(c)))
	}
	return c.JSON(http.StatusCreated, inv)
}

func (s *Server) handleGetInvestigation(c echo.Context) error {
	inv, err := s.d.Repo.GetAIInvestigation(c.Request().Context(), c.Param("id"), claims(c).EntityIDs)
	if err != nil {
		return c.JSON(http.StatusNotFound, domain.NotFoundProblem("investigation not found", traceID(c)))
	}
	return c.JSON(http.StatusOK, inv)
}

func (s *Server) handleInvestigationFeedback(c echo.Context) error {
	var body struct {
		Feedback string `json:"feedback"`
		Comment  string `json:"comment"`
	}
	if err := c.Bind(&body); err != nil || (body.Feedback != "HELPFUL" && body.Feedback != "NOT_HELPFUL") {
		return c.JSON(http.StatusBadRequest, domain.ValidationProblem("INVALID_FEEDBACK", "feedback must be HELPFUL or NOT_HELPFUL", traceID(c)))
	}
	if _, err := s.d.Repo.GetAIInvestigation(c.Request().Context(), c.Param("id"), claims(c).EntityIDs); err != nil {
		return c.JSON(http.StatusNotFound, domain.NotFoundProblem("investigation not found", traceID(c)))
	}
	if err := s.d.Repo.SetAIFeedback(c.Request().Context(), c.Param("id"), body.Feedback, body.Comment); err != nil {
		return c.JSON(http.StatusInternalServerError, domain.NewProblem(http.StatusInternalServerError, "INTERNAL", "Error", err.Error(), traceID(c)))
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "recorded"})
}

func (s *Server) handleListPatterns(c echo.Context) error {
	pats, err := s.d.Repo.ListAIPatterns(c.Request().Context(), claims(c).EntityIDs)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, domain.NewProblem(http.StatusInternalServerError, "INTERNAL", "Error", err.Error(), traceID(c)))
	}
	return c.JSON(http.StatusOK, map[string]any{"items": pats})
}

func (s *Server) handlePatternStatus(c echo.Context) error {
	var body struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	if err := c.Bind(&body); err != nil || strings.TrimSpace(body.Reason) == "" {
		return c.JSON(http.StatusBadRequest, domain.ValidationProblem("REASON_REQUIRED", "status and reason are required", traceID(c)))
	}
	if body.Status != "OPEN" && body.Status != "ACKNOWLEDGED" && body.Status != "RESOLVED" {
		return c.JSON(http.StatusBadRequest, domain.ValidationProblem("INVALID_STATUS", "invalid pattern status", traceID(c)))
	}
	if err := s.d.Repo.UpdateAIPatternStatus(c.Request().Context(), c.Param("id"), body.Status); err != nil {
		return c.JSON(http.StatusNotFound, domain.NotFoundProblem("pattern not found", traceID(c)))
	}
	return c.JSON(http.StatusOK, map[string]string{"status": body.Status})
}

func (s *Server) handleAuditVerify(c echo.Context) error {
	res, err := s.d.Repo.VerifyAuditScope(c.Request().Context(), c.QueryParam("invoiceId"), claims(c).EntityIDs)
	if err != nil {
		return c.JSON(http.StatusNotFound, domain.NotFoundProblem(err.Error(), traceID(c)))
	}
	if !res.Valid && s.d.Metrics != nil {
		s.d.Metrics.AuditVerifyFailures.Inc()
	}
	return c.JSON(http.StatusOK, res)
}

func defaultDate(s string) string {
	if s != "" {
		return s
	}
	return time.Now().UTC().Format("2006-01-02")
}

// Unused import safety helper for context checks in future extensions
var _ = context.Background
