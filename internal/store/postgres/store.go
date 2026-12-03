package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"invoiceflow/internal/audit"
	"invoiceflow/internal/domain"
	"invoiceflow/internal/store"
)

// Store implements store.Repository backed by PostgreSQL via pgxpool.
type Store struct {
	Pool *pgxpool.Pool
}

func NewStore(ctx context.Context, dsn string) (*Store, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{Pool: pool}, nil
}

func (s *Store) Close() {
	if s.Pool != nil {
		s.Pool.Close()
	}
}

func (s *Store) GetEntity(ctx context.Context, entityID string) (store.Entity, error) {
	var e store.Entity
	err := s.Pool.QueryRow(ctx, `SELECT id::text, legal_name, tin FROM entities WHERE id = $1::uuid`, entityID).
		Scan(&e.ID, &e.LegalName, &e.TIN)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Entity{}, store.ErrNotFound
	}
	return e, err
}

func (s *Store) ListActiveEntities(ctx context.Context) ([]store.Entity, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id::text, legal_name, tin FROM entities ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Entity
	for rows.Next() {
		var e store.Entity
		if err := rows.Scan(&e.ID, &e.LegalName, &e.TIN); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) GetIdempotencyKey(ctx context.Context, entityID, key string) (*store.IdempotencyRecord, error) {
	var r store.IdempotencyRecord
	err := s.Pool.QueryRow(ctx,
		`SELECT entity_id::text, idem_key, request_hash, status_code, response_body
		   FROM idempotency_keys WHERE entity_id = $1::uuid AND idem_key = $2`,
		entityID, key).Scan(&r.EntityID, &r.Key, &r.RequestHash, &r.StatusCode, &r.ResponseBody)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *Store) SaveIdempotencyKey(ctx context.Context, rec store.IdempotencyRecord) error {
	_, err := s.Pool.Exec(ctx,
		`INSERT INTO idempotency_keys (entity_id, idem_key, request_hash, status_code, response_body)
		 VALUES ($1::uuid, $2, $3, $4, $5::jsonb)
		 ON CONFLICT (entity_id, idem_key) DO NOTHING`,
		rec.EntityID, rec.Key, rec.RequestHash, rec.StatusCode, string(rec.ResponseBody))
	return err
}

func (s *Store) GetOrCreateBatch(ctx context.Context, entityID, sourceSystem, batchRef string, total int) (store.Batch, error) {
	var b store.Batch
	err := s.Pool.QueryRow(ctx,
		`INSERT INTO ingest_batches (entity_id, source_system, batch_ref, total_count)
		 VALUES ($1::uuid, $2, $3, $4)
		 ON CONFLICT (entity_id, source_system, batch_ref) DO UPDATE SET total_count = ingest_batches.total_count
		 RETURNING id::text, entity_id::text, source_system, batch_ref, total_count, accepted_count, duplicate_count, conflict_count, created_at`,
		entityID, sourceSystem, batchRef, total).
		Scan(&b.ID, &b.EntityID, &b.SourceSystem, &b.BatchRef, &b.TotalCount, &b.AcceptedCount, &b.DuplicateCount, &b.ConflictCount, &b.CreatedAt)
	return b, err
}

func (s *Store) UpdateBatchCounts(ctx context.Context, batchID string, accepted, duplicates, conflicts int) error {
	_, err := s.Pool.Exec(ctx,
		`UPDATE ingest_batches
		    SET accepted_count = accepted_count + $2,
		        duplicate_count = duplicate_count + $3,
		        conflict_count = conflict_count + $4
		  WHERE id = $1::uuid`,
		batchID, accepted, duplicates, conflicts)
	return err
}

func (s *Store) GetBatch(ctx context.Context, batchID string, entityIDs []string) (store.Batch, map[string]int, error) {
	var b store.Batch
	err := s.Pool.QueryRow(ctx,
		`SELECT id::text, entity_id::text, source_system, batch_ref, total_count, accepted_count, duplicate_count, conflict_count, created_at
		   FROM ingest_batches WHERE id = $1::uuid`,
		batchID).Scan(&b.ID, &b.EntityID, &b.SourceSystem, &b.BatchRef, &b.TotalCount, &b.AcceptedCount, &b.DuplicateCount, &b.ConflictCount, &b.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Batch{}, nil, store.ErrNotFound
	}
	if err != nil {
		return store.Batch{}, nil, err
	}
	if !hasEntity(entityIDs, b.EntityID) {
		return store.Batch{}, nil, store.ErrNotFound
	}
	rows, err := s.Pool.Query(ctx, `SELECT status::text, count(*) FROM invoices WHERE batch_id = $1::uuid GROUP BY status`, batchID)
	if err != nil {
		return store.Batch{}, nil, err
	}
	defer rows.Close()
	counts := make(map[string]int)
	for rows.Next() {
		var st string
		var cnt int
		if err := rows.Scan(&st, &cnt); err != nil {
			return store.Batch{}, nil, err
		}
		counts[st] = cnt
	}
	return b, counts, rows.Err()
}

func (s *Store) InsertInvoice(ctx context.Context, in store.NewInvoice) (store.InsertResult, error) {
	v := in.Version
	if v <= 0 {
		v = 1
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return store.InsertResult{}, err
	}
	defer tx.Rollback(ctx)

	var id string
	err = tx.QueryRow(ctx,
		`INSERT INTO invoices
		   (entity_id, batch_id, source_system, source_txn_id, document_type, version, raw_object_key, raw_hash, trace_id)
		 VALUES ($1::uuid, NULLIF($2,'')::uuid, $3, $4, $5, $6, $7, $8, $9)
		 ON CONFLICT (entity_id, source_system, source_txn_id, document_type, version) DO NOTHING
		 RETURNING id::text`,
		in.EntityID, in.BatchID, in.SourceSystem, in.SourceTxnID, string(in.DocumentType), v, in.RawObjectKey, in.RawHash, in.TraceID).
		Scan(&id)
	if err == nil {
		if err := audit.Append(ctx, tx, audit.Event{
			EntityID: in.EntityID, InvoiceID: id, EventType: "INGESTED",
			To: string(domain.StatusReceived), Actor: "system:" + in.SourceSystem,
			Payload: map[string]any{"batchId": in.BatchID, "sourceTxnId": in.SourceTxnID, "version": v},
			TraceID: in.TraceID,
		}); err != nil {
			return store.InsertResult{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return store.InsertResult{}, err
		}
		return store.InsertResult{ID: id, Created: true}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return store.InsertResult{}, err
	}
	var existingID, existingHash string
	err = tx.QueryRow(ctx,
		`SELECT id::text, raw_hash FROM invoices
		  WHERE entity_id = $1::uuid AND source_system = $2 AND source_txn_id = $3
		    AND document_type = $4 AND version = $5`,
		in.EntityID, in.SourceSystem, in.SourceTxnID, string(in.DocumentType), v).
		Scan(&existingID, &existingHash)
	if err != nil {
		return store.InsertResult{}, err
	}
	return store.InsertResult{ID: existingID, Conflict: existingHash != in.RawHash}, nil
}

func (s *Store) CreateInvoiceVersion(ctx context.Context, rejectedID string, canonical domain.CanonicalInvoice, actor, reason, traceID string) (domain.Invoice, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return domain.Invoice{}, err
	}
	defer tx.Rollback(ctx)

	var orig domain.Invoice
	var st string
	err = tx.QueryRow(ctx,
		`SELECT id::text, entity_id::text, COALESCE(batch_id::text,''), source_system, source_txn_id, document_type, version, raw_object_key, raw_hash, COALESCE(mapping_version,''), status::text
		   FROM invoices WHERE id = $1::uuid`, rejectedID).
		Scan(&orig.ID, &orig.EntityID, &orig.BatchID, &orig.SourceSystem, &orig.SourceTxnID, &orig.DocumentType, &orig.Version, &orig.RawObjectKey, &orig.RawHash, &orig.MappingVersion, &st)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Invoice{}, store.ErrNotFound
	}
	if err != nil {
		return domain.Invoice{}, err
	}
	orig.Status = domain.Status(st)
	if orig.Status != domain.StatusRejected {
		return domain.Invoice{}, fmt.Errorf("only REJECTED invoices support new versions")
	}

	var maxVer int
	_ = tx.QueryRow(ctx,
		`SELECT COALESCE(MAX(version), 0) FROM invoices
		  WHERE entity_id=$1::uuid AND source_system=$2 AND source_txn_id=$3 AND document_type=$4`,
		orig.EntityID, orig.SourceSystem, orig.SourceTxnID, string(orig.DocumentType)).Scan(&maxVer)
	nextVer := maxVer + 1
	canonBytes, err := json.Marshal(canonical)
	if err != nil {
		return domain.Invoice{}, err
	}
	var newID string
	err = tx.QueryRow(ctx,
		`INSERT INTO invoices
		   (entity_id, batch_id, source_system, source_txn_id, document_type, version, parent_invoice_id, invoice_number, raw_object_key, raw_hash, canonical, mapping_version, status, trace_id)
		 VALUES ($1::uuid, NULLIF($2,'')::uuid, $3, $4, $5, $6, $7::uuid, $8, $9, $10, $11::jsonb, $12, 'RECEIVED', $13)
		 RETURNING id::text`,
		orig.EntityID, orig.BatchID, orig.SourceSystem, orig.SourceTxnID, string(orig.DocumentType), nextVer, orig.ID, canonical.InvoiceNumber, orig.RawObjectKey, orig.RawHash, string(canonBytes), orig.MappingVersion, traceID).
		Scan(&newID)
	if err != nil {
		return domain.Invoice{}, err
	}
	if err := audit.Append(ctx, tx, audit.Event{
		EntityID: orig.EntityID, InvoiceID: newID, EventType: "VERSION_CREATED",
		To: string(domain.StatusReceived), Actor: actor,
		Payload: map[string]any{"parentInvoiceId": orig.ID, "version": nextVer, "reason": reason},
		TraceID: traceID,
	}); err != nil {
		return domain.Invoice{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Invoice{}, err
	}
	return s.GetInvoice(ctx, newID, nil)
}

func (s *Store) CreateCreditNote(ctx context.Context, origID string, canonical domain.CanonicalInvoice, actor, reason, traceID string) (domain.Invoice, error) {
	orig, err := s.GetInvoice(ctx, origID, nil)
	if err != nil {
		return domain.Invoice{}, err
	}
	if orig.Status != domain.StatusAccepted {
		return domain.Invoice{}, fmt.Errorf("credit note requires ACCEPTED invoice")
	}
	canonical.DocumentType = domain.DocTypeCreditNote
	canonical.OriginalInvoiceID = orig.ID
	canonBytes, err := json.Marshal(canonical)
	if err != nil {
		return domain.Invoice{}, err
	}
	sum := sha256.Sum256(canonBytes)
	rawHash := hex.EncodeToString(sum[:])

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return domain.Invoice{}, err
	}
	defer tx.Rollback(ctx)
	txnID := orig.SourceTxnID + "-CN-" + uuid.NewString()[:8]
	var newID string
	err = tx.QueryRow(ctx,
		`INSERT INTO invoices
		   (entity_id, source_system, source_txn_id, document_type, version, parent_invoice_id, invoice_number, raw_object_key, raw_hash, canonical, mapping_version, status, trace_id)
		 VALUES ($1::uuid, $2, $3, 'CREDIT_NOTE', 1, $4::uuid, $5, $6, $7, $8::jsonb, 'direct-credit-note', 'TRANSFORMED', $9)
		 RETURNING id::text`,
		orig.EntityID, orig.SourceSystem, txnID, orig.ID, canonical.InvoiceNumber, "raw/credit-note/"+uuid.NewString()+".json", rawHash, string(canonBytes), traceID).
		Scan(&newID)
	if err != nil {
		return domain.Invoice{}, err
	}
	if err := audit.Append(ctx, tx, audit.Event{
		EntityID: orig.EntityID, InvoiceID: newID, EventType: "CREDIT_NOTE_CREATED",
		To: string(domain.StatusTransformed), Actor: actor,
		Payload: map[string]any{"originalInvoiceId": orig.ID, "reason": reason},
		TraceID: traceID,
	}); err != nil {
		return domain.Invoice{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Invoice{}, err
	}
	return s.GetInvoice(ctx, newID, nil)
}

func (s *Store) GetInvoice(ctx context.Context, id string, entityIDs []string) (domain.Invoice, error) {
	var inv domain.Invoice
	var st, docType string
	var canonJSON []byte
	err := s.Pool.QueryRow(ctx,
		`SELECT id::text, entity_id::text, COALESCE(batch_id::text,''), source_system, source_txn_id,
		        document_type, version, COALESCE(parent_invoice_id::text,''), COALESCE(invoice_number,''),
		        COALESCE(customer_id::text,''), raw_object_key, raw_hash, canonical,
		        COALESCE(mapping_version,''), COALESCE(rule_set_version,''), status::text,
		        COALESCE(status_reason,''), COALESCE(ubl_object_key,''), COALESCE(ubl_hash,''),
		        COALESCE(submission_id::text,''), COALESCE(lhdn_document_uuid,''), COALESCE(lhdn_long_id,''),
		        pdf_status, COALESCE(pdf_object_key,''), notify_status, COALESCE(trace_id,''),
		        row_version, created_at, updated_at
		   FROM invoices WHERE id = $1::uuid`, id).
		Scan(&inv.ID, &inv.EntityID, &inv.BatchID, &inv.SourceSystem, &inv.SourceTxnID,
			&docType, &inv.Version, &inv.ParentInvoiceID, &inv.InvoiceNumber,
			&inv.CustomerID, &inv.RawObjectKey, &inv.RawHash, &canonJSON,
			&inv.MappingVersion, &inv.RuleSetVersion, &st,
			&inv.StatusReason, &inv.UBLObjectKey, &inv.UBLHash,
			&inv.SubmissionID, &inv.LHDNDocumentUUID, &inv.LHDNLongID,
			&inv.PDFStatus, &inv.PDFObjectKey, &inv.NotifyStatus, &inv.TraceID,
			&inv.RowVersion, &inv.CreatedAt, &inv.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Invoice{}, store.ErrNotFound
	}
	if err != nil {
		return domain.Invoice{}, err
	}
	if !hasEntity(entityIDs, inv.EntityID) {
		return domain.Invoice{}, store.ErrNotFound
	}
	inv.Status = domain.Status(st)
	inv.DocumentType = domain.DocumentType(docType)
	if len(canonJSON) > 0 {
		var c domain.CanonicalInvoice
		if err := json.Unmarshal(canonJSON, &c); err == nil {
			inv.Canonical = &c
		}
	}
	return inv, nil
}

func (s *Store) ListInvoices(ctx context.Context, f store.InvoiceFilter) ([]domain.Invoice, string, error) {
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var conds []string
	var args []any
	idx := 1
	if len(f.EntityIDs) > 0 {
		conds = append(conds, fmt.Sprintf("entity_id::text = ANY($%d)", idx))
		args = append(args, f.EntityIDs)
		idx++
	}
	if f.Status != "" {
		conds = append(conds, fmt.Sprintf("status::text = $%d", idx))
		args = append(args, f.Status)
		idx++
	}
	if f.InvoiceNumber != "" {
		conds = append(conds, fmt.Sprintf("invoice_number ILIKE $%d", idx))
		args = append(args, "%"+f.InvoiceNumber+"%")
		idx++
	}
	if f.LHDNUUID != "" {
		conds = append(conds, fmt.Sprintf("lhdn_document_uuid = $%d", idx))
		args = append(args, f.LHDNUUID)
		idx++
	}
	if f.BatchID != "" {
		conds = append(conds, fmt.Sprintf("batch_id::text = $%d", idx))
		args = append(args, f.BatchID)
		idx++
	}
	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}
	args = append(args, limit)
	q := fmt.Sprintf(
		`SELECT id::text FROM invoices %s ORDER BY created_at DESC LIMIT $%d`,
		where, idx)
	rows, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, "", err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	var out []domain.Invoice
	for _, id := range ids {
		inv, err := s.GetInvoice(ctx, id, f.EntityIDs)
		if err == nil {
			out = append(out, inv)
		}
	}
	nextCursor := ""
	if len(out) == limit {
		nextCursor = out[len(out)-1].ID
	}
	return out, nextCursor, nil
}

func (s *Store) InvoiceStatusCounts(ctx context.Context, entityIDs []string) (map[string]int, error) {
	q := `SELECT status::text, count(*) FROM invoices`
	var args []any
	if len(entityIDs) > 0 {
		q += ` WHERE entity_id::text = ANY($1)`
		args = append(args, entityIDs)
	}
	q += ` GROUP BY status`
	rows, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[string]int)
	for rows.Next() {
		var st string
		var cnt int
		if err := rows.Scan(&st, &cnt); err != nil {
			return nil, err
		}
		counts[st] = cnt
	}
	return counts, rows.Err()
}

func (s *Store) InvoiceNumberExists(ctx context.Context, entityID string, docType domain.DocumentType, number, excludeInvoiceID string) (bool, error) {
	if number == "" {
		return false, nil
	}
	var exists bool
	err := s.Pool.QueryRow(ctx,
		`SELECT EXISTS(
		   SELECT 1 FROM invoices
		    WHERE entity_id = $1::uuid AND document_type = $2 AND invoice_number = $3
		      AND id::text <> $4 AND status NOT IN ('REJECTED','CANCELLED')
		 )`, entityID, string(docType), number, excludeInvoiceID).Scan(&exists)
	return exists, err
}

func (s *Store) GetCustomerByExternalID(ctx context.Context, entityID, externalID string) (*store.Customer, error) {
	var c store.Customer
	err := s.Pool.QueryRow(ctx,
		`SELECT id::text, entity_id::text, external_id, name, COALESCE(tin,''), COALESCE(email,'')
		   FROM customers WHERE entity_id = $1::uuid AND external_id = $2`,
		entityID, externalID).Scan(&c.ID, &c.EntityID, &c.ExternalID, &c.Name, &c.TIN, &c.Email)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *Store) ListCustomerInvoices(ctx context.Context, entityID, customerExternalOrID string, entityIDs []string) ([]domain.Invoice, error) {
	rows, err := s.Pool.Query(ctx,
		`SELECT i.id::text FROM invoices i
		   LEFT JOIN customers c ON c.id = i.customer_id
		  WHERE ($1 = '' OR i.entity_id::text = $1)
		    AND (i.customer_id::text = $2 OR c.external_id = $2 OR i.canonical->'customer'->>'externalId' = $2)
		  ORDER BY i.created_at DESC LIMIT 100`,
		entityID, customerExternalOrID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	var out []domain.Invoice
	for _, id := range ids {
		inv, err := s.GetInvoice(ctx, id, entityIDs)
		if err == nil {
			out = append(out, inv)
		}
	}
	return out, nil
}

func (s *Store) GetValidationErrors(ctx context.Context, invoiceID string) ([]domain.ValidationError, error) {
	rows, err := s.Pool.Query(ctx,
		`SELECT id, invoice_id::text, stage, COALESCE(rule_set_version,''), rule_code, severity,
		        COALESCE(field_path,''), COALESCE(expected,''), COALESCE(actual,''), message, resolved_at, created_at
		   FROM validation_errors WHERE invoice_id = $1::uuid ORDER BY id`, invoiceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.ValidationError
	for rows.Next() {
		var ve domain.ValidationError
		if err := rows.Scan(&ve.ID, &ve.InvoiceID, &ve.Stage, &ve.RuleSetVersion, &ve.RuleCode, &ve.Severity,
			&ve.FieldPath, &ve.Expected, &ve.Actual, &ve.Message, &ve.ResolvedAt, &ve.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, ve)
	}
	return out, rows.Err()
}

func (s *Store) Transition(ctx context.Context, p store.TransitionParams) error {
	if !domain.CanTransition(p.From, p.To) {
		return fmt.Errorf("illegal transition %s -> %s", p.From, p.To)
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var entityID string
	err = tx.QueryRow(ctx,
		`UPDATE invoices
		    SET status = $3::invoice_status, row_version = row_version + 1, updated_at = now()
		  WHERE id = $1::uuid AND status = $2::invoice_status
		  RETURNING entity_id::text`,
		p.InvoiceID, string(p.From), string(p.To)).Scan(&entityID)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.ErrStale
	}
	if err != nil {
		return err
	}

	if p.Canonical != nil {
		canonBytes, err := json.Marshal(p.Canonical)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx,
			`UPDATE invoices SET canonical = $2::jsonb, invoice_number = NULLIF($3,''), mapping_version = COALESCE(NULLIF($4,''), mapping_version)
			  WHERE id = $1::uuid`,
			p.InvoiceID, string(canonBytes), p.Canonical.InvoiceNumber, p.MappingVersion)
		if err != nil {
			return err
		}
	}
	if p.RuleSetVersion != "" || p.UBLObjectKey != "" || p.UBLHash != "" || p.Reason != "" {
		_, err = tx.Exec(ctx,
			`UPDATE invoices
			    SET rule_set_version = COALESCE(NULLIF($2,''), rule_set_version),
			        ubl_object_key   = COALESCE(NULLIF($3,''), ubl_object_key),
			        ubl_hash         = COALESCE(NULLIF($4,''), ubl_hash),
			        status_reason    = COALESCE(NULLIF($5,''), status_reason)
			  WHERE id = $1::uuid`,
			p.InvoiceID, p.RuleSetVersion, p.UBLObjectKey, p.UBLHash, p.Reason)
		if err != nil {
			return err
		}
	}
	if p.To == domain.StatusValidated {
		_, err = tx.Exec(ctx, `UPDATE validation_errors SET resolved_at = now() WHERE invoice_id = $1::uuid AND resolved_at IS NULL`, p.InvoiceID)
		if err != nil {
			return err
		}
	}
	for _, ve := range p.Errors {
		_, err = tx.Exec(ctx,
			`INSERT INTO validation_errors (invoice_id, stage, rule_set_version, rule_code, severity, field_path, expected, actual, message)
			 VALUES ($1::uuid, $2, NULLIF($3,''), $4, $5, NULLIF($6,''), NULLIF($7,''), NULLIF($8,''), $9)`,
			p.InvoiceID, ve.Stage, ve.RuleSetVersion, ve.RuleCode, ve.Severity, ve.FieldPath, ve.Expected, ve.Actual, ve.Message)
		if err != nil {
			return err
		}
	}
	if p.OutboxTopic != "" && len(p.OutboxPayload) > 0 {
		_, err = tx.Exec(ctx,
			`INSERT INTO outbox (entity_id, aggregate_id, topic, payload) VALUES ($1::uuid, $2::uuid, $3, $4::jsonb)`,
			entityID, p.InvoiceID, p.OutboxTopic, string(p.OutboxPayload))
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE invoices SET notify_status = 'PENDING' WHERE id = $1::uuid`, p.InvoiceID)
		if err != nil {
			return err
		}
	}
	payload := p.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	if p.Reason != "" {
		payload["reason"] = p.Reason
	}
	if err := audit.Append(ctx, tx, audit.Event{
		EntityID: entityID, InvoiceID: p.InvoiceID, EventType: p.EventType,
		From: string(p.From), To: string(p.To), Actor: p.Actor, Payload: payload, TraceID: p.TraceID,
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) UpdatePDFResult(ctx context.Context, invoiceID, pdfStatus, pdfObjectKey string) error {
	_, err := s.Pool.Exec(ctx,
		`UPDATE invoices SET pdf_status = $2, pdf_object_key = COALESCE(NULLIF($3,''), pdf_object_key), updated_at = now()
		  WHERE id = $1::uuid`, invoiceID, pdfStatus, pdfObjectKey)
	return err
}

func (s *Store) UpdateNotifyStatus(ctx context.Context, invoiceID, notifyStatus string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE invoices SET notify_status = $2 WHERE id = $1::uuid`, invoiceID, notifyStatus)
	return err
}

func (s *Store) GetAuditTimeline(ctx context.Context, invoiceID string) ([]audit.Event, error) {
	rows, err := s.Pool.Query(ctx,
		`SELECT id, entity_id::text, invoice_id::text, seq, event_type, COALESCE(from_status,''), COALESCE(to_status,''),
		        actor, payload, prev_hash, hash, COALESCE(trace_id,''), created_at
		   FROM audit_events WHERE invoice_id = $1::uuid ORDER BY seq`, invoiceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []audit.Event
	for rows.Next() {
		var ev audit.Event
		var payloadBytes []byte
		if err := rows.Scan(&ev.ID, &ev.EntityID, &ev.InvoiceID, &ev.Seq, &ev.EventType, &ev.From, &ev.To,
			&ev.Actor, &payloadBytes, &ev.PrevHash, &ev.Hash, &ev.TraceID, &ev.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(payloadBytes, &ev.Payload)
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *Store) VerifyAuditScope(ctx context.Context, invoiceID string, entityIDs []string) (audit.VerificationResult, error) {
	if invoiceID != "" {
		if _, err := s.GetInvoice(ctx, invoiceID, entityIDs); err != nil {
			return audit.VerificationResult{}, err
		}
		evs, err := s.GetAuditTimeline(ctx, invoiceID)
		if err != nil {
			return audit.VerificationResult{}, err
		}
		return audit.VerifyChain(evs), nil
	}
	rows, err := s.Pool.Query(ctx, `SELECT DISTINCT invoice_id::text FROM audit_events WHERE invoice_id IS NOT NULL ORDER BY invoice_id::text`)
	if err != nil {
		return audit.VerificationResult{}, err
	}
	defer rows.Close()
	var invIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return audit.VerificationResult{}, err
		}
		invIDs = append(invIDs, id)
	}
	var allFailures []string
	var total int
	var tips []string
	for _, id := range invIDs {
		evs, err := s.GetAuditTimeline(ctx, id)
		if err != nil {
			return audit.VerificationResult{}, err
		}
		res := audit.VerifyChain(evs)
		total += res.EventCount
		if res.RootHash != "" {
			tips = append(tips, res.RootHash)
		}
		for _, f := range res.Failures {
			allFailures = append(allFailures, fmt.Sprintf("invoice %s: %s", id, f))
		}
	}
	return audit.VerificationResult{
		Valid: len(allFailures) == 0, EventCount: total, RootHash: audit.ComputeCheckpointRoot(tips), Failures: allFailures,
	}, nil
}

func (s *Store) SaveAuditCheckpoint(ctx context.Context, entityID, day string, lastEventID int64, rootHash string) error {
	_, err := s.Pool.Exec(ctx,
		`INSERT INTO audit_checkpoints (entity_id, day, last_event_id, root_hash)
		 VALUES ($1::uuid, $2::date, $3, $4)
		 ON CONFLICT (entity_id, day) DO UPDATE SET last_event_id = EXCLUDED.last_event_id, root_hash = EXCLUDED.root_hash`,
		entityID, day, lastEventID, rootHash)
	return err
}

func (s *Store) ClaimReadyToSubmit(ctx context.Context, entityID string, maxDocs int, _ int, actor string) (*store.Submission, []store.SubmissionItem, error) {
	if maxDocs <= 0 {
		maxDocs = 50
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(ctx)

	subID := uuid.NewString()
	rows, err := tx.Query(ctx,
		`WITH picked AS (
		   SELECT id FROM invoices
		    WHERE entity_id = $1::uuid AND status = 'READY_TO_SUBMIT'
		    ORDER BY created_at LIMIT $2 FOR UPDATE SKIP LOCKED
		 )
		 UPDATE invoices i
		    SET status = 'SUBMITTING', submission_id = $3::uuid, row_version = i.row_version + 1, updated_at = now()
		   FROM picked
		  WHERE i.id = picked.id
		 RETURNING i.id::text, COALESCE(i.invoice_number, i.id::text), COALESCE(i.ubl_hash,''), COALESCE(i.trace_id,'')`,
		entityID, maxDocs, subID)
	if err != nil {
		return nil, nil, err
	}
	var items []store.SubmissionItem
	h := sha256.New()
	var traces []string
	for rows.Next() {
		var invID, code, ublHash, traceID string
		if err := rows.Scan(&invID, &code, &ublHash, &traceID); err != nil {
			rows.Close()
			return nil, nil, err
		}
		_, _ = h.Write([]byte(invID + ":" + ublHash))
		items = append(items, store.SubmissionItem{
			SubmissionID: subID,
			InvoiceID:    invID,
			CodeNumber:   code,
		})
		traces = append(traces, traceID)
	}
	rows.Close()
	if len(items) == 0 {
		return nil, nil, nil
	}
	reqHash := hex.EncodeToString(h.Sum(nil))
	_, err = tx.Exec(ctx,
		`INSERT INTO submissions (id, entity_id, status, doc_count, request_hash) VALUES ($1::uuid, $2::uuid, 'PREPARED', $3, $4)`,
		subID, entityID, len(items), reqHash)
	if err != nil {
		return nil, nil, err
	}
	for i, it := range items {
		_, err = tx.Exec(ctx,
			`INSERT INTO submission_items (submission_id, invoice_id, code_number) VALUES ($1::uuid, $2::uuid, $3)`,
			subID, it.InvoiceID, it.CodeNumber)
		if err != nil {
			return nil, nil, err
		}
		if err := audit.Append(ctx, tx, audit.Event{
			EntityID: entityID, InvoiceID: it.InvoiceID, EventType: "BATCHED_FOR_SUBMIT",
			From: string(domain.StatusReadyToSubmit), To: string(domain.StatusSubmitting), Actor: actor,
			Payload: map[string]any{"submissionId": subID}, TraceID: traces[i],
		}); err != nil {
			return nil, nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return &store.Submission{
		ID: subID, EntityID: entityID, Status: "PREPARED", DocCount: len(items), RequestHash: reqHash, PreparedAt: time.Now().UTC(),
	}, items, nil
}

func (s *Store) GetSubmission(ctx context.Context, id string) (store.Submission, []store.SubmissionItem, error) {
	var sub store.Submission
	err := s.Pool.QueryRow(ctx,
		`SELECT id::text, entity_id::text, status, doc_count, request_hash, COALESCE(lhdn_submission_uid,''), attempts, COALESCE(last_error,''), prepared_at, sent_at, completed_at
		   FROM submissions WHERE id = $1::uuid`, id).
		Scan(&sub.ID, &sub.EntityID, &sub.Status, &sub.DocCount, &sub.RequestHash, &sub.LHDNSubmissionUID, &sub.Attempts, &sub.LastError, &sub.PreparedAt, &sub.SentAt, &sub.CompletedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Submission{}, nil, store.ErrNotFound
	}
	if err != nil {
		return store.Submission{}, nil, err
	}
	rows, err := s.Pool.Query(ctx,
		`SELECT submission_id::text, invoice_id::text, code_number, COALESCE(lhdn_document_uuid,''), COALESCE(intake_status,''), COALESCE(final_status,''), errors
		   FROM submission_items WHERE submission_id = $1::uuid`, id)
	if err != nil {
		return store.Submission{}, nil, err
	}
	defer rows.Close()
	var items []store.SubmissionItem
	for rows.Next() {
		var it store.SubmissionItem
		if err := rows.Scan(&it.SubmissionID, &it.InvoiceID, &it.CodeNumber, &it.LHDNDocumentUUID, &it.IntakeStatus, &it.FinalStatus, &it.Errors); err != nil {
			return store.Submission{}, nil, err
		}
		items = append(items, it)
	}
	return sub, items, rows.Err()
}

func (s *Store) MarkSubmissionSending(ctx context.Context, id string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE submissions SET status = 'SENDING', attempts = attempts + 1, sent_at = now() WHERE id = $1::uuid`, id)
	return err
}

func (s *Store) MarkSubmissionUnknown(ctx context.Context, id, reason string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE submissions SET status = 'UNKNOWN', last_error = $2 WHERE id = $1::uuid`, id, reason)
	return err
}

func (s *Store) MarkSubmissionFailed(ctx context.Context, id, reason string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE submissions SET status = 'FAILED', last_error = $2 WHERE id = $1::uuid`, id, reason)
	return err
}

func (s *Store) RevertSubmissionToPrepared(ctx context.Context, id, reason string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE submissions SET status = 'PREPARED', last_error = $2 WHERE id = $1::uuid`, id, reason)
	return err
}

func (s *Store) ApplySubmitSuccess(ctx context.Context, sub store.Submission, lhdnUID string, acceptedIDs []string, rejected map[string][]domain.ValidationError, actor string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `UPDATE submissions SET status = 'SUBMITTED', lhdn_submission_uid = $2 WHERE id = $1::uuid`, sub.ID, lhdnUID)
	if err != nil {
		return err
	}
	acceptedSet := make(map[string]bool)
	for _, id := range acceptedIDs {
		acceptedSet[id] = true
	}
	rows, err := tx.Query(ctx, `SELECT invoice_id::text FROM submission_items WHERE submission_id = $1::uuid`, sub.ID)
	if err != nil {
		return err
	}
	var itemIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		itemIDs = append(itemIDs, id)
	}
	rows.Close()
	for _, invID := range itemIDs {
		if errs, isRej := rejected[invID]; isRej {
			raw, _ := json.Marshal(errs)
			_, _ = tx.Exec(ctx, `UPDATE submission_items SET intake_status='REJECTED', final_status='REJECTED', errors=$3::jsonb WHERE submission_id=$1::uuid AND invoice_id=$2::uuid`, sub.ID, invID, string(raw))
			var traceID string
			if err := tx.QueryRow(ctx, `UPDATE invoices SET status='REJECTED', row_version=row_version+1, updated_at=now() WHERE id=$1::uuid AND status='SUBMITTING' RETURNING COALESCE(trace_id,'')`, invID).Scan(&traceID); err == nil {
				for _, ve := range errs {
					_, _ = tx.Exec(ctx, `INSERT INTO validation_errors (invoice_id, stage, rule_code, severity, field_path, message) VALUES ($1::uuid,'LHDN',$2,$3,$4,$5)`, invID, ve.RuleCode, ve.Severity, ve.FieldPath, ve.Message)
				}
				_ = audit.Append(ctx, tx, audit.Event{EntityID: sub.EntityID, InvoiceID: invID, EventType: "LHDN_INTAKE_REJECTED", From: "SUBMITTING", To: "REJECTED", Actor: actor, Payload: map[string]any{"submissionUid": lhdnUID}, TraceID: traceID})
			}
		} else if acceptedSet[invID] || len(acceptedIDs) == 0 {
			_, _ = tx.Exec(ctx, `UPDATE submission_items SET intake_status='ACCEPTED' WHERE submission_id=$1::uuid AND invoice_id=$2::uuid`, sub.ID, invID)
			var traceID string
			if err := tx.QueryRow(ctx, `UPDATE invoices SET status='SUBMITTED', row_version=row_version+1, updated_at=now() WHERE id=$1::uuid AND status='SUBMITTING' RETURNING COALESCE(trace_id,'')`, invID).Scan(&traceID); err == nil {
				_ = audit.Append(ctx, tx, audit.Event{EntityID: sub.EntityID, InvoiceID: invID, EventType: "SUBMITTED_TO_LHDN", From: "SUBMITTING", To: "SUBMITTED", Actor: actor, Payload: map[string]any{"submissionUid": lhdnUID}, TraceID: traceID})
			}
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) ApplyPollResults(ctx context.Context, sub store.Submission, updates []store.PollItemUpdate, actor string) (bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	for _, u := range updates {
		if u.Accepted {
			_, _ = tx.Exec(ctx, `UPDATE submission_items SET final_status='VALID', lhdn_document_uuid=$3 WHERE submission_id=$1::uuid AND invoice_id=$2::uuid`, sub.ID, u.InvoiceID, u.LHDNDocumentUUID)
			var invNum, srcSys, srcTxn, traceID string
			err := tx.QueryRow(ctx,
				`UPDATE invoices SET status='ACCEPTED', lhdn_document_uuid=$2, lhdn_long_id=$3, pdf_status='PENDING', notify_status='PENDING', row_version=row_version+1, updated_at=now()
				  WHERE id=$1::uuid AND status='SUBMITTED'
				  RETURNING COALESCE(invoice_number,''), source_system, source_txn_id, COALESCE(trace_id,'')`,
				u.InvoiceID, u.LHDNDocumentUUID, u.LHDNLongID).Scan(&invNum, &srcSys, &srcTxn, &traceID)
			if err == nil {
				_ = audit.Append(ctx, tx, audit.Event{EntityID: sub.EntityID, InvoiceID: u.InvoiceID, EventType: "LHDN_ACCEPTED", From: "SUBMITTED", To: "ACCEPTED", Actor: actor, Payload: map[string]any{"lhdnDocumentUuid": u.LHDNDocumentUUID, "lhdnLongId": u.LHDNLongID}, TraceID: traceID})
				payload, _ := json.Marshal(map[string]any{"eventId": "evt_" + uuid.NewString(), "type": "invoice.accepted", "occurredAt": time.Now().UTC().Format(time.RFC3339), "invoice": map[string]any{"id": u.InvoiceID, "sourceSystem": srcSys, "sourceTxnId": srcTxn, "invoiceNumber": invNum, "status": "ACCEPTED", "lhdnDocumentUuid": u.LHDNDocumentUUID}})
				_, _ = tx.Exec(ctx, `INSERT INTO outbox (entity_id, aggregate_id, topic, payload) VALUES ($1::uuid,$2::uuid,'invoice.accepted',$3::jsonb)`, sub.EntityID, u.InvoiceID, string(payload))
			}
		} else {
			_, _ = tx.Exec(ctx, `UPDATE submission_items SET final_status='INVALID', errors=$3::jsonb WHERE submission_id=$1::uuid AND invoice_id=$2::uuid`, sub.ID, u.InvoiceID, string(u.RawLHDNErrors))
			var invNum, srcSys, srcTxn, traceID string
			err := tx.QueryRow(ctx,
				`UPDATE invoices SET status='REJECTED', notify_status='PENDING', row_version=row_version+1, updated_at=now()
				  WHERE id=$1::uuid AND status='SUBMITTED'
				  RETURNING COALESCE(invoice_number,''), source_system, source_txn_id, COALESCE(trace_id,'')`,
				u.InvoiceID).Scan(&invNum, &srcSys, &srcTxn, &traceID)
			if err == nil {
				for _, ve := range u.Errors {
					_, _ = tx.Exec(ctx, `INSERT INTO validation_errors (invoice_id, stage, rule_code, severity, field_path, message) VALUES ($1::uuid,'LHDN',$2,$3,$4,$5)`, u.InvoiceID, ve.RuleCode, ve.Severity, ve.FieldPath, ve.Message)
				}
				_ = audit.Append(ctx, tx, audit.Event{EntityID: sub.EntityID, InvoiceID: u.InvoiceID, EventType: "LHDN_REJECTED", From: "SUBMITTED", To: "REJECTED", Actor: actor, Payload: map[string]any{"errors": len(u.Errors)}, TraceID: traceID})
				payload, _ := json.Marshal(map[string]any{"eventId": "evt_" + uuid.NewString(), "type": "invoice.rejected", "occurredAt": time.Now().UTC().Format(time.RFC3339), "invoice": map[string]any{"id": u.InvoiceID, "sourceSystem": srcSys, "sourceTxnId": srcTxn, "invoiceNumber": invNum, "status": "REJECTED"}})
				_, _ = tx.Exec(ctx, `INSERT INTO outbox (entity_id, aggregate_id, topic, payload) VALUES ($1::uuid,$2::uuid,'invoice.rejected',$3::jsonb)`, sub.EntityID, u.InvoiceID, string(payload))
			}
		}
	}
	var remaining int
	_ = tx.QueryRow(ctx, `SELECT count(*) FROM submission_items WHERE submission_id=$1::uuid AND COALESCE(final_status,'') = ''`, sub.ID).Scan(&remaining)
	allTerminal := remaining == 0
	if allTerminal {
		_, _ = tx.Exec(ctx, `UPDATE submissions SET status='COMPLETE', completed_at=now() WHERE id=$1::uuid`, sub.ID)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return allTerminal, nil
}

func (s *Store) FetchDueOutbox(ctx context.Context, asOf time.Time, limit int) ([]store.OutboxEvent, error) {
	if limit <= 0 {
		limit = 50
	}
	if asOf.IsZero() {
		asOf = time.Now().UTC()
	}
	rows, err := s.Pool.Query(ctx,
		`SELECT id, entity_id::text, aggregate_id::text, topic, payload, status, attempts, next_attempt_at, COALESCE(last_error,''), created_at
		   FROM outbox WHERE status = 'PENDING' AND next_attempt_at <= $1 ORDER BY id LIMIT $2 FOR UPDATE SKIP LOCKED`, asOf, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.OutboxEvent
	for rows.Next() {
		var ev store.OutboxEvent
		if err := rows.Scan(&ev.ID, &ev.EntityID, &ev.AggregateID, &ev.Topic, &ev.Payload, &ev.Status, &ev.Attempts, &ev.NextAttemptAt, &ev.LastError, &ev.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *Store) MarkOutboxSent(ctx context.Context, id int64, invoiceID string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE outbox SET status='SENT' WHERE id=$1`, id)
	if err == nil && invoiceID != "" {
		_, _ = s.Pool.Exec(ctx, `UPDATE invoices SET notify_status='SENT' WHERE id=$1::uuid`, invoiceID)
	}
	return err
}

func (s *Store) RescheduleOutbox(ctx context.Context, id int64, invoiceID string, nextAttempt time.Time, lastErr string, dead bool) error {
	st := "PENDING"
	if dead {
		st = "DEAD"
	}
	_, err := s.Pool.Exec(ctx, `UPDATE outbox SET status=$2, attempts=attempts+1, next_attempt_at=$3, last_error=$4 WHERE id=$1`, id, st, nextAttempt, lastErr)
	if err == nil && dead && invoiceID != "" {
		_, _ = s.Pool.Exec(ctx, `UPDATE invoices SET notify_status='DEAD' WHERE id=$1::uuid`, invoiceID)
	}
	return err
}

func (s *Store) ListWebhookEndpoints(ctx context.Context, entityID string) ([]store.WebhookEndpoint, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id::text, entity_id::text, url, secret_ref, active FROM webhook_endpoints WHERE entity_id=$1::uuid AND active=true`, entityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.WebhookEndpoint
	for rows.Next() {
		var ep store.WebhookEndpoint
		if err := rows.Scan(&ep.ID, &ep.EntityID, &ep.URL, &ep.SecretRef, &ep.Active); err != nil {
			return nil, err
		}
		out = append(out, ep)
	}
	return out, rows.Err()
}

func (s *Store) SaveWebhookEndpoint(ctx context.Context, ep store.WebhookEndpoint) (store.WebhookEndpoint, error) {
	err := s.Pool.QueryRow(ctx,
		`INSERT INTO webhook_endpoints (entity_id, url, secret_ref, active) VALUES ($1::uuid,$2,$3,$4) RETURNING id::text`,
		ep.EntityID, ep.URL, ep.SecretRef, ep.Active).Scan(&ep.ID)
	return ep, err
}

func (s *Store) GetActiveRuleSet(ctx context.Context) (*store.RuleSet, error) {
	var rs store.RuleSet
	var eff time.Time
	err := s.Pool.QueryRow(ctx, `SELECT version, status, effective_from, definition, created_by, created_at FROM rule_sets WHERE status='ACTIVE' LIMIT 1`).
		Scan(&rs.Version, &rs.Status, &eff, &rs.Definition, &rs.CreatedBy, &rs.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, store.ErrNotFound
	}
	rs.EffectiveFrom = eff.Format("2006-01-02")
	return &rs, err
}

func (s *Store) ListRuleSets(ctx context.Context) ([]store.RuleSet, error) {
	rows, err := s.Pool.Query(ctx, `SELECT version, status, effective_from, definition, created_by, created_at FROM rule_sets ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.RuleSet
	for rows.Next() {
		var rs store.RuleSet
		var eff time.Time
		if err := rows.Scan(&rs.Version, &rs.Status, &eff, &rs.Definition, &rs.CreatedBy, &rs.CreatedAt); err != nil {
			return nil, err
		}
		rs.EffectiveFrom = eff.Format("2006-01-02")
		out = append(out, rs)
	}
	return out, rows.Err()
}

func (s *Store) SaveRuleSet(ctx context.Context, rs store.RuleSet) error {
	if rs.Status == "" {
		rs.Status = "DRAFT"
	}
	_, err := s.Pool.Exec(ctx,
		`INSERT INTO rule_sets (version, status, effective_from, definition, created_by)
		 VALUES ($1, $2, $3::date, $4::jsonb, $5)
		 ON CONFLICT (version) DO UPDATE SET definition = EXCLUDED.definition`,
		rs.Version, rs.Status, rs.EffectiveFrom, string(rs.Definition), rs.CreatedBy)
	return err
}

func (s *Store) ActivateRuleSet(ctx context.Context, version, _ string, _ string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	_, _ = tx.Exec(ctx, `UPDATE rule_sets SET status='RETIRED' WHERE status='ACTIVE'`)
	ct, err := tx.Exec(ctx, `UPDATE rule_sets SET status='ACTIVE' WHERE version=$1`, version)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return store.ErrNotFound
	}
	return tx.Commit(ctx)
}

func (s *Store) ListUsers(ctx context.Context) ([]store.User, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id::text, email, role, entity_ids::text[], active FROM users ORDER BY email`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.User
	for rows.Next() {
		var u store.User
		if err := rows.Scan(&u.ID, &u.Email, &u.Role, &u.EntityIDs, &u.Active); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) GetUserByEmail(ctx context.Context, email string) (*store.User, error) {
	var u store.User
	err := s.Pool.QueryRow(ctx, `SELECT id::text, email, role, entity_ids::text[], active FROM users WHERE email=$1`, email).
		Scan(&u.ID, &u.Email, &u.Role, &u.EntityIDs, &u.Active)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &u, err
}

func (s *Store) SaveUser(ctx context.Context, u store.User) (store.User, error) {
	err := s.Pool.QueryRow(ctx,
		`INSERT INTO users (email, role, entity_ids, active) VALUES ($1,$2,$3::uuid[],$4)
		 ON CONFLICT (email) DO UPDATE SET role=EXCLUDED.role, entity_ids=EXCLUDED.entity_ids, active=EXCLUDED.active
		 RETURNING id::text`,
		u.Email, u.Role, u.EntityIDs, u.Active).Scan(&u.ID)
	return u, err
}

func (s *Store) FindStuckInvoices(ctx context.Context, status domain.Status, olderThan time.Duration) ([]domain.Invoice, error) {
	cutoff := time.Now().UTC().Add(-olderThan)
	rows, err := s.Pool.Query(ctx, `SELECT id::text FROM invoices WHERE status=$1::invoice_status AND updated_at <= $2 LIMIT 200`, string(status), cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Invoice
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			if inv, err := s.GetInvoice(ctx, id, nil); err == nil {
				out = append(out, inv)
			}
		}
	}
	return out, rows.Err()
}

func (s *Store) FindStaleSendingSubmissions(ctx context.Context, olderThan time.Duration) ([]store.Submission, error) {
	cutoff := time.Now().UTC().Add(-olderThan)
	rows, err := s.Pool.Query(ctx, `SELECT id::text FROM submissions WHERE status='SENDING' AND sent_at <= $1 LIMIT 100`, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Submission
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			if sub, _, err := s.GetSubmission(ctx, id); err == nil {
				out = append(out, sub)
			}
		}
	}
	return out, rows.Err()
}

func (s *Store) FindPendingPDFInvoices(ctx context.Context, olderThan time.Duration) ([]domain.Invoice, error) {
	cutoff := time.Now().UTC().Add(-olderThan)
	rows, err := s.Pool.Query(ctx, `SELECT id::text FROM invoices WHERE status='ACCEPTED' AND pdf_status='PENDING' AND updated_at <= $1 LIMIT 200`, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Invoice
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			if inv, err := s.GetInvoice(ctx, id, nil); err == nil {
				out = append(out, inv)
			}
		}
	}
	return out, rows.Err()
}

func (s *Store) SaveAIInvestigation(ctx context.Context, inv store.AIInvestigation) (store.AIInvestigation, error) {
	err := s.Pool.QueryRow(ctx,
		`INSERT INTO ai_investigations (entity_id, invoice_id, pattern_id, trigger, status, model, prompt_version, input_hash, context_snapshot_key, output, verification, tokens_in, tokens_out, latency_ms, created_by)
		 VALUES ($1::uuid,$2::uuid,NULLIF($3,'')::uuid,$4,$5,$6,$7,$8,$9,$10::jsonb,$11::jsonb,$12,$13,$14,$15)
		 RETURNING id::text, created_at`,
		inv.EntityID, inv.InvoiceID, inv.PatternID, inv.Trigger, inv.Status, inv.Model, inv.PromptVersion, inv.InputHash, inv.ContextSnapshotKey,
		nullJSON(inv.Output), nullJSON(inv.Verification), inv.TokensIn, inv.TokensOut, inv.LatencyMs, inv.CreatedBy).
		Scan(&inv.ID, &inv.CreatedAt)
	return inv, err
}

func (s *Store) GetAIInvestigation(ctx context.Context, id string, entityIDs []string) (store.AIInvestigation, error) {
	var inv store.AIInvestigation
	err := s.Pool.QueryRow(ctx,
		`SELECT id::text, entity_id::text, invoice_id::text, COALESCE(pattern_id::text,''), trigger, status, COALESCE(model,''), prompt_version, input_hash, COALESCE(context_snapshot_key,''), output, verification, tokens_in, tokens_out, latency_ms, COALESCE(feedback,''), COALESCE(feedback_comment,''), created_by, created_at
		   FROM ai_investigations WHERE id=$1::uuid`, id).
		Scan(&inv.ID, &inv.EntityID, &inv.InvoiceID, &inv.PatternID, &inv.Trigger, &inv.Status, &inv.Model, &inv.PromptVersion, &inv.InputHash, &inv.ContextSnapshotKey, &inv.Output, &inv.Verification, &inv.TokensIn, &inv.TokensOut, &inv.LatencyMs, &inv.Feedback, &inv.FeedbackComment, &inv.CreatedBy, &inv.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) || !hasEntity(entityIDs, inv.EntityID) {
		return store.AIInvestigation{}, store.ErrNotFound
	}
	return inv, err
}

func (s *Store) GetAIInvestigationByHash(ctx context.Context, entityID, inputHash string) (*store.AIInvestigation, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `SELECT id::text FROM ai_investigations WHERE entity_id=$1::uuid AND input_hash=$2 AND status='DONE' ORDER BY created_at DESC LIMIT 1`, entityID, inputHash).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	inv, err := s.GetAIInvestigation(ctx, id, nil)
	return &inv, err
}

func (s *Store) ListHelpfulByRule(ctx context.Context, entityID, ruleCode string, limit int) ([]store.AIInvestigation, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id::text FROM ai_investigations WHERE entity_id=$1::uuid AND feedback='HELPFUL' AND output::text ILIKE $2 ORDER BY created_at DESC LIMIT $3`, entityID, "%"+ruleCode+"%", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.AIInvestigation
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			if inv, err := s.GetAIInvestigation(ctx, id, nil); err == nil {
				out = append(out, inv)
			}
		}
	}
	return out, rows.Err()
}

func (s *Store) SetAIFeedback(ctx context.Context, id, feedback, comment string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE ai_investigations SET feedback=$2, feedback_comment=$3 WHERE id=$1::uuid`, id, feedback, comment)
	return err
}

func (s *Store) ListSimilarFailures(ctx context.Context, entityID, ruleCode string, limit int) ([]domain.Invoice, int, error) {
	var total int
	_ = s.Pool.QueryRow(ctx,
		`SELECT count(DISTINCT i.id) FROM validation_errors ve JOIN invoices i ON i.id=ve.invoice_id
		  WHERE i.entity_id=$1::uuid AND ve.rule_code=$2 AND ve.created_at >= now() - interval '7 days'`,
		entityID, ruleCode).Scan(&total)
	rows, err := s.Pool.Query(ctx,
		`SELECT DISTINCT i.id::text FROM validation_errors ve JOIN invoices i ON i.id=ve.invoice_id
		  WHERE i.entity_id=$1::uuid AND ve.rule_code=$2 AND ve.created_at >= now() - interval '7 days' LIMIT $3`,
		entityID, ruleCode, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []domain.Invoice
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			if inv, err := s.GetInvoice(ctx, id, nil); err == nil {
				out = append(out, inv)
			}
		}
	}
	return out, total, rows.Err()
}

func (s *Store) UpsertAIPattern(ctx context.Context, p store.AIPattern) (store.AIPattern, error) {
	err := s.Pool.QueryRow(ctx,
		`INSERT INTO ai_patterns (entity_id, pattern_key, stage, rule_code, field_path, source_system, first_seen, last_seen, occurrence_count, status, explanation)
		 VALUES ($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9,COALESCE(NULLIF($10,''),'OPEN'),$11::jsonb)
		 ON CONFLICT (entity_id, pattern_key) DO UPDATE SET
		   last_seen = EXCLUDED.last_seen,
		   occurrence_count = EXCLUDED.occurrence_count,
		   explanation = COALESCE(EXCLUDED.explanation, ai_patterns.explanation),
		   status = CASE WHEN ai_patterns.status='RESOLVED' THEN 'OPEN' ELSE ai_patterns.status END
		 RETURNING id::text, status`,
		p.EntityID, p.PatternKey, p.Stage, p.RuleCode, p.FieldPath, p.SourceSystem, p.FirstSeen, p.LastSeen, p.OccurrenceCount, p.Status, nullJSON(p.Explanation)).
		Scan(&p.ID, &p.Status)
	return p, err
}

func (s *Store) ListAIPatterns(ctx context.Context, entityIDs []string) ([]store.AIPattern, error) {
	q := `SELECT id::text, entity_id::text, pattern_key, stage, rule_code, COALESCE(field_path,''), COALESCE(source_system,''), first_seen, last_seen, occurrence_count, status, explanation FROM ai_patterns`
	var args []any
	if len(entityIDs) > 0 {
		q += ` WHERE entity_id::text = ANY($1)`
		args = append(args, entityIDs)
	}
	q += ` ORDER BY occurrence_count DESC`
	rows, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.AIPattern
	for rows.Next() {
		var p store.AIPattern
		if err := rows.Scan(&p.ID, &p.EntityID, &p.PatternKey, &p.Stage, &p.RuleCode, &p.FieldPath, &p.SourceSystem, &p.FirstSeen, &p.LastSeen, &p.OccurrenceCount, &p.Status, &p.Explanation); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OccurrenceCount > out[j].OccurrenceCount })
	return out, rows.Err()
}

func (s *Store) UpdateAIPatternStatus(ctx context.Context, id, status string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE ai_patterns SET status=$2 WHERE id=$1::uuid`, id, status)
	return err
}

func hasEntity(entityIDs []string, target string) bool {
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

func nullJSON(b json.RawMessage) *string {
	if len(b) == 0 {
		return nil
	}
	s := string(b)
	return &s
}
