package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"invoiceflow/internal/audit"
	"invoiceflow/internal/domain"
	"invoiceflow/internal/store"
)

const DemoEntityID = "6f1d2c9e-0000-4000-8000-000000000001"

// Store is a concurrency-safe in-memory implementation of store.Repository.
type Store struct {
	mu               sync.RWMutex
	entities         map[string]store.Entity
	customers        map[string]store.Customer
	batches          map[string]store.Batch
	batchKeys        map[string]string
	idempotency      map[string]store.IdempotencyRecord
	invoices         map[string]domain.Invoice
	invoiceKeys      map[string]string
	validationErrors map[string][]domain.ValidationError
	auditEvents      map[string][]audit.Event
	auditCheckpoints map[string]string
	submissions      map[string]store.Submission
	subItems         map[string][]store.SubmissionItem
	outbox           []store.OutboxEvent
	webhooks         map[string]store.WebhookEndpoint
	ruleSets         map[string]store.RuleSet
	users            map[string]store.User
	investigations   map[string]store.AIInvestigation
	patterns         map[string]store.AIPattern
	nextOutboxID     int64
	nextErrID        int64
	nextAuditID      int64
}

// NewStore creates an in-memory Repository pre-seeded with the demo entity, customers, rule set, and users.
func NewStore() *Store {
	s := &Store{
		entities:         make(map[string]store.Entity),
		customers:        make(map[string]store.Customer),
		batches:          make(map[string]store.Batch),
		batchKeys:        make(map[string]string),
		idempotency:      make(map[string]store.IdempotencyRecord),
		invoices:         make(map[string]domain.Invoice),
		invoiceKeys:      make(map[string]string),
		validationErrors: make(map[string][]domain.ValidationError),
		auditEvents:      make(map[string][]audit.Event),
		auditCheckpoints: make(map[string]string),
		submissions:      make(map[string]store.Submission),
		subItems:         make(map[string][]store.SubmissionItem),
		webhooks:         make(map[string]store.WebhookEndpoint),
		ruleSets:         make(map[string]store.RuleSet),
		users:            make(map[string]store.User),
		investigations:   make(map[string]store.AIInvestigation),
		patterns:         make(map[string]store.AIPattern),
	}
	s.seed()
	return s
}

func (s *Store) seed() {
	s.entities[DemoEntityID] = store.Entity{
		ID:        DemoEntityID,
		LegalName: "Demo Telco Sdn Bhd",
		TIN:       "C0000000001",
	}
	for _, c := range []store.Customer{
		{ID: uuid.NewString(), EntityID: DemoEntityID, ExternalID: "C101", Name: "Ahmad Telecom Trading", TIN: "IG0000000101", Email: "billing@ahmad-demo.example"},
		{ID: uuid.NewString(), EntityID: DemoEntityID, ExternalID: "C102", Name: "Demo Customer Sdn Bhd", TIN: "IG0000000001", Email: "ap@demo-customer.example"},
		{ID: uuid.NewString(), EntityID: DemoEntityID, ExternalID: "C103", Name: "KL Fiber Logistics", TIN: "C0000000103", Email: "finance@klfiber.example"},
		{ID: uuid.NewString(), EntityID: DemoEntityID, ExternalID: "C104", Name: "Penang Digital Retail", TIN: "IG0000000104", Email: "accounts@penangretail.example"},
	} {
		s.customers[DemoEntityID+":"+c.ExternalID] = c
	}
	for _, u := range []store.User{
		{ID: uuid.NewString(), Email: "finance@demo.invoiceflow.local", Role: "FINANCE", EntityIDs: []string{DemoEntityID}, Active: true},
		{ID: uuid.NewString(), Email: "support@demo.invoiceflow.local", Role: "SUPPORT", EntityIDs: []string{DemoEntityID}, Active: true},
		{ID: uuid.NewString(), Email: "sre@demo.invoiceflow.local", Role: "SRE", EntityIDs: []string{DemoEntityID}, Active: true},
		{ID: uuid.NewString(), Email: "auditor@demo.invoiceflow.local", Role: "AUDITOR", EntityIDs: []string{DemoEntityID}, Active: true},
		{ID: uuid.NewString(), Email: "admin@demo.invoiceflow.local", Role: "ADMIN", EntityIDs: []string{DemoEntityID}, Active: true},
	} {
		s.users[u.Email] = u
	}
	def := json.RawMessage(`{
  "version": "2026-12-01.1",
  "rules": [
    { "code": "MANDATORY_FIELD_MISSING", "type": "required", "field": "invoiceNumber", "severity": "ERROR" },
    { "code": "TIN_MISSING", "type": "required", "field": "customer.tin", "severity": "ERROR" },
    { "code": "TIN_FORMAT_INVALID", "type": "regex", "field": "customer.tin", "pattern": "^(C|IG)[0-9]{10,12}$", "severity": "ERROR" },
    { "code": "TIN_CUSTOMER_MISMATCH", "type": "lookup_match", "field": "customer.tin", "table": "customers", "key": "customer.externalId", "column": "tin", "severity": "ERROR" },
    { "code": "CURRENCY_UNSUPPORTED", "type": "enum", "field": "currency", "allowed": ["MYR", "USD", "SGD"], "severity": "ERROR" },
    { "code": "DATE_OUT_OF_WINDOW", "type": "date_window", "field": "issueDate", "maxPastDays": 90, "maxFutureDays": 1, "severity": "ERROR" },
    { "code": "TAX_RATE_UNKNOWN", "type": "enum", "field": "lines[].taxCategory", "allowed": ["SST", "SST_EXEMPT", "ZERO_RATED"], "severity": "ERROR" },
    { "code": "LINE_TOTAL_MISMATCH", "type": "line_math", "field": "lines[].lineTotal", "tolerance": "0.02", "severity": "ERROR" },
    { "code": "TAX_TOTAL_MISMATCH", "type": "sum_equals", "field": "totals.tax", "of": "lines[].taxAmount", "tolerance": "0.02", "severity": "ERROR" },
    { "code": "GROSS_TOTAL_MISMATCH", "type": "gross_equals", "field": "totals.gross", "tolerance": "0.02", "severity": "ERROR" },
    { "code": "DUPLICATE_INVOICE_NUMBER", "type": "unique", "field": "invoiceNumber", "severity": "ERROR" }
  ]
}`)
	s.ruleSets["2026-12-01.1"] = store.RuleSet{
		Version:       "2026-12-01.1",
		Status:        "ACTIVE",
		EffectiveFrom: "2026-12-01",
		Definition:    def,
		CreatedBy:     "seed",
		CreatedAt:     time.Now().UTC(),
	}
	epID := "a1000000-0000-4000-8000-000000000001"
	s.webhooks[epID] = store.WebhookEndpoint{
		ID:        epID,
		EntityID:  DemoEntityID,
		URL:       "http://localhost:8091/webhooks/invoiceflow",
		SecretRef: "env:SAP_WEBHOOK_SECRET",
		Active:    true,
	}
}

func (s *Store) appendAuditLocked(entityID, invoiceID, eventType, from, to, actor, traceID string, payload map[string]any) error {
	existing := s.auditEvents[invoiceID]
	seq := len(existing) + 1
	prev := audit.GenesisPrevHash
	if len(existing) > 0 {
		prev = existing[len(existing)-1].Hash
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	s.nextAuditID++
	ev := audit.Event{
		ID:        s.nextAuditID,
		EntityID:  entityID,
		InvoiceID: invoiceID,
		Seq:       seq,
		EventType: eventType,
		From:      from,
		To:        to,
		Actor:     actor,
		Payload:   payload,
		PrevHash:  prev,
		TraceID:   traceID,
		CreatedAt: now,
	}
	h, err := audit.ComputeHash(prev, ev)
	if err != nil {
		return err
	}
	ev.Hash = h
	s.auditEvents[invoiceID] = append(existing, ev)
	return nil
}

func containsScope(entityIDs []string, target string) bool {
	if len(entityIDs) == 0 {
		return true
	}
	for _, id := range entityIDs {
		if id == target {
			return true
		}
	}
	return false
}

func (s *Store) GetEntity(_ context.Context, entityID string) (store.Entity, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.entities[entityID]
	if !ok {
		return store.Entity{}, store.ErrNotFound
	}
	return e, nil
}

func (s *Store) ListActiveEntities(_ context.Context) ([]store.Entity, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]store.Entity, 0, len(s.entities))
	for _, e := range s.entities {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *Store) GetIdempotencyKey(_ context.Context, entityID, key string) (*store.IdempotencyRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.idempotency[entityID+":"+key]
	if !ok {
		return nil, nil
	}
	cp := rec
	return &cp, nil
}

func (s *Store) SaveIdempotencyKey(_ context.Context, rec store.IdempotencyRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.idempotency[rec.EntityID+":"+rec.Key] = rec
	return nil
}

func (s *Store) GetOrCreateBatch(_ context.Context, entityID, sourceSystem, batchRef string, total int) (store.Batch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := entityID + ":" + sourceSystem + ":" + batchRef
	if id, ok := s.batchKeys[k]; ok {
		return s.batches[id], nil
	}
	b := store.Batch{
		ID:           uuid.NewString(),
		EntityID:     entityID,
		SourceSystem: sourceSystem,
		BatchRef:     batchRef,
		TotalCount:   total,
		CreatedAt:    time.Now().UTC(),
	}
	s.batchKeys[k] = b.ID
	s.batches[b.ID] = b
	return b, nil
}

func (s *Store) UpdateBatchCounts(_ context.Context, batchID string, accepted, duplicates, conflicts int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.batches[batchID]
	if !ok {
		return store.ErrNotFound
	}
	b.AcceptedCount += accepted
	b.DuplicateCount += duplicates
	b.ConflictCount += conflicts
	s.batches[batchID] = b
	return nil
}

func (s *Store) GetBatch(_ context.Context, batchID string, entityIDs []string) (store.Batch, map[string]int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, ok := s.batches[batchID]
	if !ok || !containsScope(entityIDs, b.EntityID) {
		return store.Batch{}, nil, store.ErrNotFound
	}
	counts := make(map[string]int)
	for _, inv := range s.invoices {
		if inv.BatchID == batchID {
			counts[string(inv.Status)]++
		}
	}
	return b, counts, nil
}

func invoiceBizKey(entityID, source, txnID string, docType domain.DocumentType, version int) string {
	return fmt.Sprintf("%s|%s|%s|%s|%d", entityID, source, txnID, docType, version)
}

func (s *Store) InsertInvoice(_ context.Context, in store.NewInvoice) (store.InsertResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := in.Version
	if v <= 0 {
		v = 1
	}
	k := invoiceBizKey(in.EntityID, in.SourceSystem, in.SourceTxnID, in.DocumentType, v)
	if existingID, ok := s.invoiceKeys[k]; ok {
		existing := s.invoices[existingID]
		return store.InsertResult{
			ID:       existingID,
			Created:  false,
			Conflict: existing.RawHash != in.RawHash,
		}, nil
	}
	now := time.Now().UTC()
	inv := domain.Invoice{
		ID:              uuid.NewString(),
		EntityID:        in.EntityID,
		BatchID:         in.BatchID,
		SourceSystem:    in.SourceSystem,
		SourceTxnID:     in.SourceTxnID,
		DocumentType:    in.DocumentType,
		Version:         v,
		ParentInvoiceID: in.ParentID,
		RawObjectKey:    in.RawObjectKey,
		RawHash:         in.RawHash,
		Status:          domain.StatusReceived,
		PDFStatus:       "NONE",
		NotifyStatus:    "NONE",
		TraceID:         in.TraceID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	s.invoices[inv.ID] = inv
	s.invoiceKeys[k] = inv.ID
	if err := s.appendAuditLocked(inv.EntityID, inv.ID, "INGESTED", "", string(domain.StatusReceived), "system:"+in.SourceSystem, in.TraceID, map[string]any{
		"batchId": in.BatchID, "sourceTxnId": in.SourceTxnID, "version": v,
	}); err != nil {
		return store.InsertResult{}, err
	}
	return store.InsertResult{ID: inv.ID, Created: true}, nil
}

func (s *Store) CreateInvoiceVersion(_ context.Context, rejectedID string, canonical domain.CanonicalInvoice, actor, reason, traceID string) (domain.Invoice, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	orig, ok := s.invoices[rejectedID]
	if !ok {
		return domain.Invoice{}, store.ErrNotFound
	}
	if orig.Status != domain.StatusRejected {
		return domain.Invoice{}, fmt.Errorf("invoice %s is %s, only REJECTED invoices create new versions", rejectedID, orig.Status)
	}
	nextVer := orig.Version + 1
	for {
		k := invoiceBizKey(orig.EntityID, orig.SourceSystem, orig.SourceTxnID, orig.DocumentType, nextVer)
		if _, exists := s.invoiceKeys[k]; !exists {
			break
		}
		nextVer++
	}
	now := time.Now().UTC()
	cp := canonical
	inv := domain.Invoice{
		ID:              uuid.NewString(),
		EntityID:        orig.EntityID,
		BatchID:         orig.BatchID,
		SourceSystem:    orig.SourceSystem,
		SourceTxnID:     orig.SourceTxnID,
		DocumentType:    orig.DocumentType,
		Version:         nextVer,
		ParentInvoiceID: orig.ID,
		InvoiceNumber:   canonical.InvoiceNumber,
		RawObjectKey:    orig.RawObjectKey,
		RawHash:         orig.RawHash,
		Canonical:       &cp,
		MappingVersion:  orig.MappingVersion,
		Status:          domain.StatusReceived,
		PDFStatus:       "NONE",
		NotifyStatus:    "NONE",
		TraceID:         traceID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	s.invoices[inv.ID] = inv
	s.invoiceKeys[invoiceBizKey(inv.EntityID, inv.SourceSystem, inv.SourceTxnID, inv.DocumentType, inv.Version)] = inv.ID
	if err := s.appendAuditLocked(inv.EntityID, inv.ID, "VERSION_CREATED", "", string(domain.StatusReceived), actor, traceID, map[string]any{
		"parentInvoiceId": orig.ID, "version": nextVer, "reason": reason,
	}); err != nil {
		return domain.Invoice{}, err
	}
	return inv, nil
}

func (s *Store) CreateCreditNote(_ context.Context, origID string, canonical domain.CanonicalInvoice, actor, reason, traceID string) (domain.Invoice, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	orig, ok := s.invoices[origID]
	if !ok {
		return domain.Invoice{}, store.ErrNotFound
	}
	if orig.Status != domain.StatusAccepted {
		return domain.Invoice{}, fmt.Errorf("credit notes require ACCEPTED original invoice, got %s", orig.Status)
	}
	now := time.Now().UTC()
	cp := canonical
	cp.DocumentType = domain.DocTypeCreditNote
	cp.OriginalInvoiceID = orig.ID
	b, _ := json.Marshal(cp)
	sum := sha256.Sum256(b)
	inv := domain.Invoice{
		ID:              uuid.NewString(),
		EntityID:        orig.EntityID,
		SourceSystem:    orig.SourceSystem,
		SourceTxnID:     orig.SourceTxnID + "-CN-" + uuid.NewString()[:8],
		DocumentType:    domain.DocTypeCreditNote,
		Version:         1,
		ParentInvoiceID: orig.ID,
		InvoiceNumber:   cp.InvoiceNumber,
		RawObjectKey:    "raw/credit-note/" + uuid.NewString() + ".json",
		RawHash:         hex.EncodeToString(sum[:]),
		Canonical:       &cp,
		MappingVersion:  "direct-credit-note",
		Status:          domain.StatusTransformed,
		PDFStatus:       "NONE",
		NotifyStatus:    "NONE",
		TraceID:         traceID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	s.invoices[inv.ID] = inv
	s.invoiceKeys[invoiceBizKey(inv.EntityID, inv.SourceSystem, inv.SourceTxnID, inv.DocumentType, inv.Version)] = inv.ID
	if err := s.appendAuditLocked(inv.EntityID, inv.ID, "CREDIT_NOTE_CREATED", "", string(domain.StatusTransformed), actor, traceID, map[string]any{
		"originalInvoiceId": orig.ID, "reason": reason,
	}); err != nil {
		return domain.Invoice{}, err
	}
	return inv, nil
}

func (s *Store) GetInvoice(_ context.Context, id string, entityIDs []string) (domain.Invoice, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	inv, ok := s.invoices[id]
	if !ok || !containsScope(entityIDs, inv.EntityID) {
		return domain.Invoice{}, store.ErrNotFound
	}
	return inv, nil
}

func (s *Store) ListInvoices(_ context.Context, f store.InvoiceFilter) ([]domain.Invoice, string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var list []domain.Invoice
	for _, inv := range s.invoices {
		if !containsScope(f.EntityIDs, inv.EntityID) {
			continue
		}
		if f.Status != "" && string(inv.Status) != f.Status {
			continue
		}
		if f.InvoiceNumber != "" && !strings.Contains(strings.ToLower(inv.InvoiceNumber), strings.ToLower(f.InvoiceNumber)) {
			continue
		}
		if f.LHDNUUID != "" && inv.LHDNDocumentUUID != f.LHDNUUID {
			continue
		}
		if f.BatchID != "" && inv.BatchID != f.BatchID {
			continue
		}
		if f.CustomerID != "" && inv.CustomerID != f.CustomerID && (inv.Canonical == nil || inv.Canonical.Customer.ExternalID != f.CustomerID) {
			continue
		}
		list = append(list, inv)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].ID < list[j].ID
		}
		return list[i].CreatedAt.After(list[j].CreatedAt)
	})
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if len(list) > limit {
		return list[:limit], list[limit-1].ID, nil
	}
	return list, "", nil
}

func (s *Store) InvoiceStatusCounts(_ context.Context, entityIDs []string) (map[string]int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	counts := make(map[string]int)
	for _, inv := range s.invoices {
		if !containsScope(entityIDs, inv.EntityID) {
			continue
		}
		counts[string(inv.Status)]++
	}
	return counts, nil
}

func (s *Store) InvoiceNumberExists(_ context.Context, entityID string, docType domain.DocumentType, number, excludeInvoiceID string) (bool, error) {
	if number == "" {
		return false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, inv := range s.invoices {
		if inv.ID == excludeInvoiceID || inv.EntityID != entityID || inv.DocumentType != docType {
			continue
		}
		if inv.Status == domain.StatusRejected || inv.Status == domain.StatusCancelled {
			continue
		}
		if inv.InvoiceNumber == number {
			return true, nil
		}
	}
	return false, nil
}

func (s *Store) GetCustomerByExternalID(_ context.Context, entityID, externalID string) (*store.Customer, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c, ok := s.customers[entityID+":"+externalID]
	if !ok {
		return nil, nil
	}
	cp := c
	return &cp, nil
}

func (s *Store) ListCustomerInvoices(_ context.Context, entityID, customerExternalOrID string, entityIDs []string) ([]domain.Invoice, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.Invoice
	for _, inv := range s.invoices {
		if !containsScope(entityIDs, inv.EntityID) {
			continue
		}
		if entityID != "" && inv.EntityID != entityID {
			continue
		}
		if inv.CustomerID == customerExternalOrID || (inv.Canonical != nil && inv.Canonical.Customer.ExternalID == customerExternalOrID) {
			out = append(out, inv)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (s *Store) GetValidationErrors(_ context.Context, invoiceID string) ([]domain.ValidationError, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	errs := s.validationErrors[invoiceID]
	cp := make([]domain.ValidationError, len(errs))
	copy(cp, errs)
	return cp, nil
}

func (s *Store) Transition(_ context.Context, p store.TransitionParams) error {
	if !domain.CanTransition(p.From, p.To) {
		return fmt.Errorf("illegal transition %s -> %s", p.From, p.To)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	inv, ok := s.invoices[p.InvoiceID]
	if !ok {
		return store.ErrNotFound
	}
	if inv.Status != p.From {
		return store.ErrStale
	}
	inv.Status = p.To
	inv.RowVersion++
	inv.UpdatedAt = time.Now().UTC()
	if p.Reason != "" {
		inv.StatusReason = p.Reason
	}
	if p.Canonical != nil {
		cp := *p.Canonical
		inv.Canonical = &cp
		if cp.InvoiceNumber != "" {
			inv.InvoiceNumber = cp.InvoiceNumber
		}
		if cust, exists := s.customers[inv.EntityID+":"+cp.Customer.ExternalID]; exists {
			inv.CustomerID = cust.ID
		}
	}
	if p.MappingVersion != "" {
		inv.MappingVersion = p.MappingVersion
	}
	if p.RuleSetVersion != "" {
		inv.RuleSetVersion = p.RuleSetVersion
	}
	if p.UBLObjectKey != "" {
		inv.UBLObjectKey = p.UBLObjectKey
	}
	if p.UBLHash != "" {
		inv.UBLHash = p.UBLHash
	}
	if p.To == domain.StatusValidated {
		now := time.Now().UTC()
		existing := s.validationErrors[p.InvoiceID]
		for i := range existing {
			if existing[i].ResolvedAt == nil {
				existing[i].ResolvedAt = &now
			}
		}
		s.validationErrors[p.InvoiceID] = existing
	}
	if len(p.Errors) > 0 {
		for _, e := range p.Errors {
			s.nextErrID++
			e.ID = s.nextErrID
			e.InvoiceID = p.InvoiceID
			if e.CreatedAt.IsZero() {
				e.CreatedAt = time.Now().UTC()
			}
			s.validationErrors[p.InvoiceID] = append(s.validationErrors[p.InvoiceID], e)
		}
	}
	if p.OutboxTopic != "" && len(p.OutboxPayload) > 0 {
		s.nextOutboxID++
		s.outbox = append(s.outbox, store.OutboxEvent{
			ID:            s.nextOutboxID,
			EntityID:      inv.EntityID,
			AggregateID:   inv.ID,
			Topic:         p.OutboxTopic,
			Payload:       p.OutboxPayload,
			Status:        "PENDING",
			NextAttemptAt: time.Now().UTC(),
			CreatedAt:     time.Now().UTC(),
		})
		inv.NotifyStatus = "PENDING"
	}
	s.invoices[p.InvoiceID] = inv
	payload := p.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	if p.Reason != "" {
		payload["reason"] = p.Reason
	}
	return s.appendAuditLocked(inv.EntityID, inv.ID, p.EventType, string(p.From), string(p.To), p.Actor, p.TraceID, payload)
}

func (s *Store) UpdatePDFResult(_ context.Context, invoiceID, pdfStatus, pdfObjectKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	inv, ok := s.invoices[invoiceID]
	if !ok {
		return store.ErrNotFound
	}
	inv.PDFStatus = pdfStatus
	if pdfObjectKey != "" {
		inv.PDFObjectKey = pdfObjectKey
	}
	inv.UpdatedAt = time.Now().UTC()
	s.invoices[invoiceID] = inv
	return nil
}

func (s *Store) UpdateNotifyStatus(_ context.Context, invoiceID, notifyStatus string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	inv, ok := s.invoices[invoiceID]
	if !ok {
		return store.ErrNotFound
	}
	inv.NotifyStatus = notifyStatus
	s.invoices[invoiceID] = inv
	return nil
}

func (s *Store) GetAuditTimeline(_ context.Context, invoiceID string) ([]audit.Event, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	evs := s.auditEvents[invoiceID]
	cp := make([]audit.Event, len(evs))
	copy(cp, evs)
	return cp, nil
}

func (s *Store) VerifyAuditScope(_ context.Context, invoiceID string, entityIDs []string) (audit.VerificationResult, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if invoiceID != "" {
		inv, ok := s.invoices[invoiceID]
		if !ok || !containsScope(entityIDs, inv.EntityID) {
			return audit.VerificationResult{}, store.ErrNotFound
		}
		return audit.VerifyChain(s.auditEvents[invoiceID]), nil
	}
	var allFailures []string
	var totalEvents int
	var tips []string
	var invIDs []string
	for id := range s.auditEvents {
		inv, ok := s.invoices[id]
		if ok && !containsScope(entityIDs, inv.EntityID) {
			continue
		}
		invIDs = append(invIDs, id)
	}
	sort.Strings(invIDs)
	for _, id := range invIDs {
		res := audit.VerifyChain(s.auditEvents[id])
		totalEvents += res.EventCount
		if res.RootHash != "" {
			tips = append(tips, res.RootHash)
		}
		for _, f := range res.Failures {
			allFailures = append(allFailures, fmt.Sprintf("invoice %s: %s", id, f))
		}
	}
	return audit.VerificationResult{
		Valid:      len(allFailures) == 0,
		EventCount: totalEvents,
		RootHash:   audit.ComputeCheckpointRoot(tips),
		Failures:   allFailures,
	}, nil
}

func (s *Store) SaveAuditCheckpoint(_ context.Context, entityID, day string, _ int64, rootHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.auditCheckpoints[entityID+":"+day] = rootHash
	return nil
}

// TamperAuditEvent simulates direct DB tampering (Chaos C11).
func (s *Store) TamperAuditEvent(invoiceID string, seq int, tamperedActor string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	evs := s.auditEvents[invoiceID]
	for i := range evs {
		if evs[i].Seq == seq {
			evs[i].Actor = tamperedActor
			return nil
		}
	}
	return store.ErrNotFound
}

func (s *Store) ClaimReadyToSubmit(_ context.Context, entityID string, maxDocs int, _ int, actor string) (*store.Submission, []store.SubmissionItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if maxDocs <= 0 {
		maxDocs = 50
	}
	var candidates []domain.Invoice
	for _, inv := range s.invoices {
		if inv.EntityID == entityID && inv.Status == domain.StatusReadyToSubmit {
			candidates = append(candidates, inv)
		}
	}
	if len(candidates) == 0 {
		return nil, nil, nil
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].CreatedAt.Before(candidates[j].CreatedAt) })
	if len(candidates) > maxDocs {
		candidates = candidates[:maxDocs]
	}
	subID := uuid.NewString()
	now := time.Now().UTC()
	var items []store.SubmissionItem
	h := sha256.New()
	for _, inv := range candidates {
		inv.Status = domain.StatusSubmitting
		inv.SubmissionID = subID
		inv.RowVersion++
		inv.UpdatedAt = now
		s.invoices[inv.ID] = inv
		code := inv.InvoiceNumber
		if code == "" {
			code = inv.ID
		}
		_, _ = h.Write([]byte(inv.ID + ":" + inv.UBLHash))
		items = append(items, store.SubmissionItem{
			SubmissionID: subID,
			InvoiceID:    inv.ID,
			CodeNumber:   code,
		})
		_ = s.appendAuditLocked(inv.EntityID, inv.ID, "BATCHED_FOR_SUBMIT", string(domain.StatusReadyToSubmit), string(domain.StatusSubmitting), actor, inv.TraceID, map[string]any{
			"submissionId": subID,
		})
	}
	sub := store.Submission{
		ID:          subID,
		EntityID:    entityID,
		Status:      "PREPARED",
		DocCount:    len(items),
		RequestHash: hex.EncodeToString(h.Sum(nil)),
		PreparedAt:  now,
	}
	s.submissions[subID] = sub
	s.subItems[subID] = items
	return &sub, items, nil
}

func (s *Store) GetSubmission(_ context.Context, id string) (store.Submission, []store.SubmissionItem, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sub, ok := s.submissions[id]
	if !ok {
		return store.Submission{}, nil, store.ErrNotFound
	}
	items := s.subItems[id]
	cp := make([]store.SubmissionItem, len(items))
	copy(cp, items)
	return sub, cp, nil
}

func (s *Store) MarkSubmissionSending(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub, ok := s.submissions[id]
	if !ok {
		return store.ErrNotFound
	}
	now := time.Now().UTC()
	sub.Status = "SENDING"
	sub.Attempts++
	sub.SentAt = &now
	s.submissions[id] = sub
	return nil
}

func (s *Store) MarkSubmissionUnknown(_ context.Context, id, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub, ok := s.submissions[id]
	if !ok {
		return store.ErrNotFound
	}
	sub.Status = "UNKNOWN"
	sub.LastError = reason
	s.submissions[id] = sub
	return nil
}

func (s *Store) MarkSubmissionFailed(_ context.Context, id, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub, ok := s.submissions[id]
	if !ok {
		return store.ErrNotFound
	}
	sub.Status = "FAILED"
	sub.LastError = reason
	s.submissions[id] = sub
	return nil
}

func (s *Store) RevertSubmissionToPrepared(_ context.Context, id, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub, ok := s.submissions[id]
	if !ok {
		return store.ErrNotFound
	}
	sub.Status = "PREPARED"
	sub.LastError = reason
	s.submissions[id] = sub
	return nil
}

func (s *Store) ApplySubmitSuccess(_ context.Context, sub store.Submission, lhdnUID string, acceptedIDs []string, rejected map[string][]domain.ValidationError, actor string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.submissions[sub.ID]
	if !ok {
		return store.ErrNotFound
	}
	cur.Status = "SUBMITTED"
	cur.LHDNSubmissionUID = lhdnUID
	s.submissions[sub.ID] = cur

	acceptedSet := make(map[string]bool)
	for _, id := range acceptedIDs {
		acceptedSet[id] = true
	}

	items := s.subItems[sub.ID]
	for i := range items {
		inv, exists := s.invoices[items[i].InvoiceID]
		if !exists {
			continue
		}
		if errs, isRej := rejected[items[i].InvoiceID]; isRej {
			items[i].IntakeStatus = "REJECTED"
			items[i].FinalStatus = "REJECTED"
			raw, _ := json.Marshal(errs)
			items[i].Errors = raw
			if inv.Status == domain.StatusSubmitting {
				inv.Status = domain.StatusRejected
				inv.RowVersion++
				inv.UpdatedAt = time.Now().UTC()
				s.invoices[inv.ID] = inv
				for _, ve := range errs {
					s.nextErrID++
					ve.ID = s.nextErrID
					ve.InvoiceID = inv.ID
					ve.CreatedAt = time.Now().UTC()
					s.validationErrors[inv.ID] = append(s.validationErrors[inv.ID], ve)
				}
				_ = s.appendAuditLocked(inv.EntityID, inv.ID, "LHDN_INTAKE_REJECTED", string(domain.StatusSubmitting), string(domain.StatusRejected), actor, inv.TraceID, map[string]any{
					"submissionUid": lhdnUID,
				})
			}
		} else if acceptedSet[items[i].InvoiceID] || len(acceptedIDs) == 0 {
			items[i].IntakeStatus = "ACCEPTED"
			if inv.Status == domain.StatusSubmitting {
				inv.Status = domain.StatusSubmitted
				inv.RowVersion++
				inv.UpdatedAt = time.Now().UTC()
				s.invoices[inv.ID] = inv
				_ = s.appendAuditLocked(inv.EntityID, inv.ID, "SUBMITTED_TO_LHDN", string(domain.StatusSubmitting), string(domain.StatusSubmitted), actor, inv.TraceID, map[string]any{
					"submissionUid": lhdnUID,
				})
			}
		}
	}
	s.subItems[sub.ID] = items
	return nil
}

func (s *Store) ApplyPollResults(_ context.Context, sub store.Submission, updates []store.PollItemUpdate, actor string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.submissions[sub.ID]
	if !ok {
		return false, store.ErrNotFound
	}
	byID := make(map[string]store.PollItemUpdate)
	for _, u := range updates {
		byID[u.InvoiceID] = u
	}
	items := s.subItems[sub.ID]
	allTerminal := true
	for i := range items {
		upd, ok := byID[items[i].InvoiceID]
		if !ok {
			if items[i].FinalStatus == "" {
				allTerminal = false
			}
			continue
		}
		inv, exists := s.invoices[items[i].InvoiceID]
		if !exists {
			continue
		}
		if upd.Accepted {
			items[i].FinalStatus = "VALID"
			items[i].LHDNDocumentUUID = upd.LHDNDocumentUUID
			if inv.Status == domain.StatusSubmitted {
				inv.Status = domain.StatusAccepted
				inv.LHDNDocumentUUID = upd.LHDNDocumentUUID
				inv.LHDNLongID = upd.LHDNLongID
				inv.PDFStatus = "PENDING"
				inv.NotifyStatus = "PENDING"
				inv.RowVersion++
				inv.UpdatedAt = time.Now().UTC()
				s.invoices[inv.ID] = inv
				_ = s.appendAuditLocked(inv.EntityID, inv.ID, "LHDN_ACCEPTED", string(domain.StatusSubmitted), string(domain.StatusAccepted), actor, inv.TraceID, map[string]any{
					"lhdnDocumentUuid": upd.LHDNDocumentUUID, "lhdnLongId": upd.LHDNLongID,
				})
				payload, _ := json.Marshal(map[string]any{
					"eventId":    "evt_" + uuid.NewString(),
					"type":       "invoice.accepted",
					"occurredAt": time.Now().UTC().Format(time.RFC3339),
					"invoice": map[string]any{
						"id":               inv.ID,
						"sourceSystem":     inv.SourceSystem,
						"sourceTxnId":      inv.SourceTxnID,
						"invoiceNumber":    inv.InvoiceNumber,
						"status":           inv.Status,
						"lhdnDocumentUuid": inv.LHDNDocumentUUID,
					},
				})
				s.nextOutboxID++
				s.outbox = append(s.outbox, store.OutboxEvent{
					ID:            s.nextOutboxID,
					EntityID:      inv.EntityID,
					AggregateID:   inv.ID,
					Topic:         "invoice.accepted",
					Payload:       payload,
					Status:        "PENDING",
					NextAttemptAt: time.Now().UTC(),
					CreatedAt:     time.Now().UTC(),
				})
			}
		} else {
			items[i].FinalStatus = "INVALID"
			items[i].Errors = upd.RawLHDNErrors
			if inv.Status == domain.StatusSubmitted {
				inv.Status = domain.StatusRejected
				inv.NotifyStatus = "PENDING"
				inv.RowVersion++
				inv.UpdatedAt = time.Now().UTC()
				s.invoices[inv.ID] = inv
				for _, ve := range upd.Errors {
					s.nextErrID++
					ve.ID = s.nextErrID
					ve.InvoiceID = inv.ID
					ve.CreatedAt = time.Now().UTC()
					s.validationErrors[inv.ID] = append(s.validationErrors[inv.ID], ve)
				}
				_ = s.appendAuditLocked(inv.EntityID, inv.ID, "LHDN_REJECTED", string(domain.StatusSubmitted), string(domain.StatusRejected), actor, inv.TraceID, map[string]any{
					"errors": len(upd.Errors),
				})
				payload, _ := json.Marshal(map[string]any{
					"eventId":    "evt_" + uuid.NewString(),
					"type":       "invoice.rejected",
					"occurredAt": time.Now().UTC().Format(time.RFC3339),
					"invoice": map[string]any{
						"id":            inv.ID,
						"sourceSystem":  inv.SourceSystem,
						"sourceTxnId":   inv.SourceTxnID,
						"invoiceNumber": inv.InvoiceNumber,
						"status":        inv.Status,
					},
				})
				s.nextOutboxID++
				s.outbox = append(s.outbox, store.OutboxEvent{
					ID:            s.nextOutboxID,
					EntityID:      inv.EntityID,
					AggregateID:   inv.ID,
					Topic:         "invoice.rejected",
					Payload:       payload,
					Status:        "PENDING",
					NextAttemptAt: time.Now().UTC(),
					CreatedAt:     time.Now().UTC(),
				})
			}
		}
	}
	s.subItems[sub.ID] = items
	if allTerminal {
		now := time.Now().UTC()
		cur.Status = "COMPLETE"
		cur.CompletedAt = &now
		s.submissions[sub.ID] = cur
	}
	return allTerminal, nil
}

func (s *Store) FetchDueOutbox(_ context.Context, asOf time.Time, limit int) ([]store.OutboxEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 {
		limit = 50
	}
	if asOf.IsZero() {
		asOf = time.Now().UTC()
	}
	var due []store.OutboxEvent
	for _, ev := range s.outbox {
		if ev.Status == "PENDING" && !ev.NextAttemptAt.After(asOf) {
			due = append(due, ev)
			if len(due) >= limit {
				break
			}
		}
	}
	return due, nil
}

func (s *Store) MarkOutboxSent(_ context.Context, id int64, invoiceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.outbox {
		if s.outbox[i].ID == id {
			s.outbox[i].Status = "SENT"
			break
		}
	}
	if inv, ok := s.invoices[invoiceID]; ok {
		inv.NotifyStatus = "SENT"
		s.invoices[invoiceID] = inv
	}
	return nil
}

func (s *Store) RescheduleOutbox(_ context.Context, id int64, invoiceID string, nextAttempt time.Time, lastErr string, dead bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.outbox {
		if s.outbox[i].ID == id {
			s.outbox[i].Attempts++
			s.outbox[i].LastError = lastErr
			s.outbox[i].NextAttemptAt = nextAttempt
			if dead {
				s.outbox[i].Status = "DEAD"
				if inv, ok := s.invoices[invoiceID]; ok {
					inv.NotifyStatus = "DEAD"
					s.invoices[invoiceID] = inv
				}
			}
			break
		}
	}
	return nil
}

func (s *Store) ListWebhookEndpoints(_ context.Context, entityID string) ([]store.WebhookEndpoint, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []store.WebhookEndpoint
	for _, ep := range s.webhooks {
		if ep.EntityID == entityID && ep.Active {
			out = append(out, ep)
		}
	}
	return out, nil
}

func (s *Store) SaveWebhookEndpoint(_ context.Context, ep store.WebhookEndpoint) (store.WebhookEndpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ep.ID == "" {
		ep.ID = uuid.NewString()
	}
	s.webhooks[ep.ID] = ep
	return ep, nil
}

func (s *Store) GetActiveRuleSet(_ context.Context) (*store.RuleSet, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, rs := range s.ruleSets {
		if rs.Status == "ACTIVE" {
			cp := rs
			return &cp, nil
		}
	}
	return nil, store.ErrNotFound
}

func (s *Store) ListRuleSets(_ context.Context) ([]store.RuleSet, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []store.RuleSet
	for _, rs := range s.ruleSets {
		out = append(out, rs)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version > out[j].Version })
	return out, nil
}

func (s *Store) SaveRuleSet(_ context.Context, rs store.RuleSet) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rs.Status == "" {
		rs.Status = "DRAFT"
	}
	if rs.CreatedAt.IsZero() {
		rs.CreatedAt = time.Now().UTC()
	}
	s.ruleSets[rs.Version] = rs
	return nil
}

func (s *Store) ActivateRuleSet(_ context.Context, version, _ string, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	target, ok := s.ruleSets[version]
	if !ok {
		return store.ErrNotFound
	}
	for k, rs := range s.ruleSets {
		if rs.Status == "ACTIVE" {
			rs.Status = "RETIRED"
			s.ruleSets[k] = rs
		}
	}
	target.Status = "ACTIVE"
	s.ruleSets[version] = target
	return nil
}

func (s *Store) ListUsers(_ context.Context) ([]store.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []store.User
	for _, u := range s.users {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Email < out[j].Email })
	return out, nil
}

func (s *Store) GetUserByEmail(_ context.Context, email string) (*store.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.users[email]
	if !ok {
		return nil, nil
	}
	cp := u
	return &cp, nil
}

func (s *Store) SaveUser(_ context.Context, u store.User) (store.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u.ID == "" {
		u.ID = uuid.NewString()
	}
	s.users[u.Email] = u
	return u, nil
}

func (s *Store) FindStuckInvoices(_ context.Context, status domain.Status, olderThan time.Duration) ([]domain.Invoice, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cutoff := time.Now().UTC().Add(-olderThan)
	var out []domain.Invoice
	for _, inv := range s.invoices {
		if inv.Status == status && !inv.UpdatedAt.After(cutoff) {
			out = append(out, inv)
		}
	}
	return out, nil
}

func (s *Store) FindStaleSendingSubmissions(_ context.Context, olderThan time.Duration) ([]store.Submission, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cutoff := time.Now().UTC().Add(-olderThan)
	var out []store.Submission
	for _, sub := range s.submissions {
		if sub.Status == "SENDING" && sub.SentAt != nil && !sub.SentAt.After(cutoff) {
			out = append(out, sub)
		}
	}
	return out, nil
}

func (s *Store) FindPendingPDFInvoices(_ context.Context, olderThan time.Duration) ([]domain.Invoice, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cutoff := time.Now().UTC().Add(-olderThan)
	var out []domain.Invoice
	for _, inv := range s.invoices {
		if inv.Status == domain.StatusAccepted && inv.PDFStatus == "PENDING" && !inv.UpdatedAt.After(cutoff) {
			out = append(out, inv)
		}
	}
	return out, nil
}

// ForceTimestampsForTest shifts timestamps back to deterministically exercise reconciler sweeps.
func (s *Store) ForceTimestampsForTest(invoiceID string, updatedAt time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if inv, ok := s.invoices[invoiceID]; ok {
		inv.UpdatedAt = updatedAt
		s.invoices[invoiceID] = inv
	}
}

func (s *Store) SaveAIInvestigation(_ context.Context, inv store.AIInvestigation) (store.AIInvestigation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if inv.ID == "" {
		inv.ID = uuid.NewString()
	}
	if inv.CreatedAt.IsZero() {
		inv.CreatedAt = time.Now().UTC()
	}
	s.investigations[inv.ID] = inv
	return inv, nil
}

func (s *Store) GetAIInvestigation(_ context.Context, id string, entityIDs []string) (store.AIInvestigation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	inv, ok := s.investigations[id]
	if !ok || !containsScope(entityIDs, inv.EntityID) {
		return store.AIInvestigation{}, store.ErrNotFound
	}
	return inv, nil
}

func (s *Store) GetAIInvestigationByHash(_ context.Context, entityID, inputHash string) (*store.AIInvestigation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, inv := range s.investigations {
		if inv.EntityID == entityID && inv.InputHash == inputHash && inv.Status == "DONE" {
			cp := inv
			return &cp, nil
		}
	}
	return nil, nil
}

func (s *Store) ListHelpfulByRule(_ context.Context, entityID, ruleCode string, limit int) ([]store.AIInvestigation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []store.AIInvestigation
	for _, inv := range s.investigations {
		if inv.EntityID == entityID && inv.Feedback == "HELPFUL" {
			if strings.Contains(string(inv.Output), ruleCode) {
				out = append(out, inv)
				if len(out) >= limit {
					break
				}
			}
		}
	}
	return out, nil
}

func (s *Store) SetAIFeedback(_ context.Context, id, feedback, comment string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	inv, ok := s.investigations[id]
	if !ok {
		return store.ErrNotFound
	}
	inv.Feedback = feedback
	inv.FeedbackComment = comment
	s.investigations[id] = inv
	return nil
}

func (s *Store) ListSimilarFailures(_ context.Context, entityID, ruleCode string, limit int) ([]domain.Invoice, int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cutoff := time.Now().UTC().Add(-7 * 24 * time.Hour)
	var samples []domain.Invoice
	count := 0
	for invID, errs := range s.validationErrors {
		inv, ok := s.invoices[invID]
		if !ok || inv.EntityID != entityID || inv.CreatedAt.Before(cutoff) {
			continue
		}
		matched := false
		for _, e := range errs {
			if e.RuleCode == ruleCode {
				matched = true
				break
			}
		}
		if matched {
			count++
			if len(samples) < limit {
				samples = append(samples, inv)
			}
		}
	}
	return samples, count, nil
}

func (s *Store) UpsertAIPattern(_ context.Context, p store.AIPattern) (store.AIPattern, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := p.EntityID + ":" + p.PatternKey
	if existing, ok := s.patterns[k]; ok {
		existing.LastSeen = p.LastSeen
		existing.OccurrenceCount = p.OccurrenceCount
		if len(p.Explanation) > 0 {
			existing.Explanation = p.Explanation
		}
		// Resolved patterns reopen automatically when occurrences resume (Section 12.7).
		if existing.Status == "RESOLVED" && p.OccurrenceCount > existing.OccurrenceCount {
			existing.Status = "OPEN"
		}
		if p.Status == "OPEN" && existing.Status == "RESOLVED" {
			existing.Status = "OPEN"
		}
		s.patterns[k] = existing
		return existing, nil
	}
	if p.ID == "" {
		p.ID = uuid.NewString()
	}
	if p.Status == "" {
		p.Status = "OPEN"
	}
	s.patterns[k] = p
	return p, nil
}

func (s *Store) ListAIPatterns(_ context.Context, entityIDs []string) ([]store.AIPattern, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []store.AIPattern
	for _, p := range s.patterns {
		if containsScope(entityIDs, p.EntityID) {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OccurrenceCount > out[j].OccurrenceCount })
	return out, nil
}

func (s *Store) UpdateAIPatternStatus(_ context.Context, id, status string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, p := range s.patterns {
		if p.ID == id {
			p.Status = status
			s.patterns[k] = p
			return nil
		}
	}
	return store.ErrNotFound
}
