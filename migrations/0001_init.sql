-- Migration 0001: Core InvoiceFlow Schema (Section 9.3)
-- Forward-only expand/contract compatible.

CREATE EXTENSION IF NOT EXISTS pgcrypto;

DO $$ BEGIN
  CREATE TYPE invoice_status AS ENUM (
    'RECEIVED','TRANSFORM_FAILED','TRANSFORMED','VALIDATION_FAILED','VALIDATED',
    'READY_TO_SUBMIT','SUBMITTING','SUBMITTED','ACCEPTED','REJECTED','CANCELLED'
  );
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

CREATE TABLE IF NOT EXISTS entities (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  legal_name text NOT NULL,
  tin text NOT NULL,
  config jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS customers (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  entity_id uuid NOT NULL REFERENCES entities(id),
  external_id text NOT NULL,
  name text NOT NULL,
  tin text,
  email text,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (entity_id, external_id)
);

CREATE TABLE IF NOT EXISTS ingest_batches (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  entity_id uuid NOT NULL REFERENCES entities(id),
  source_system text NOT NULL,
  batch_ref text NOT NULL,
  total_count int NOT NULL DEFAULT 0,
  accepted_count int NOT NULL DEFAULT 0,
  duplicate_count int NOT NULL DEFAULT 0,
  conflict_count int NOT NULL DEFAULT 0,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (entity_id, source_system, batch_ref)
);

CREATE TABLE IF NOT EXISTS idempotency_keys (
  entity_id uuid NOT NULL REFERENCES entities(id),
  idem_key text NOT NULL,
  request_hash text NOT NULL,
  status_code int NOT NULL,
  response_body jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (entity_id, idem_key)
);

CREATE TABLE IF NOT EXISTS invoices (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  entity_id uuid NOT NULL REFERENCES entities(id),
  batch_id uuid REFERENCES ingest_batches(id),
  source_system text NOT NULL,
  source_txn_id text NOT NULL,
  document_type text NOT NULL CHECK (document_type IN ('INVOICE','CREDIT_NOTE','DEBIT_NOTE')),
  version int NOT NULL DEFAULT 1,
  parent_invoice_id uuid REFERENCES invoices(id),
  invoice_number text,
  customer_id uuid REFERENCES customers(id),
  raw_object_key text NOT NULL,
  raw_hash text NOT NULL,
  canonical jsonb,
  mapping_version text,
  rule_set_version text,
  status invoice_status NOT NULL DEFAULT 'RECEIVED',
  status_reason text,
  ubl_object_key text,
  ubl_hash text,
  submission_id uuid,
  lhdn_document_uuid text,
  lhdn_long_id text,
  pdf_status text NOT NULL DEFAULT 'NONE' CHECK (pdf_status IN ('NONE','PENDING','DONE','FAILED')),
  pdf_object_key text,
  notify_status text NOT NULL DEFAULT 'NONE' CHECK (notify_status IN ('NONE','PENDING','SENT','DEAD')),
  trace_id text,
  row_version int NOT NULL DEFAULT 0,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (entity_id, source_system, source_txn_id, document_type, version)
);

CREATE UNIQUE INDEX IF NOT EXISTS invoices_number_uniq
  ON invoices (entity_id, document_type, invoice_number)
  WHERE invoice_number IS NOT NULL AND status NOT IN ('REJECTED','CANCELLED');
CREATE INDEX IF NOT EXISTS invoices_status_idx   ON invoices (status, updated_at);
CREATE INDEX IF NOT EXISTS invoices_entity_idx   ON invoices (entity_id, created_at DESC);
CREATE INDEX IF NOT EXISTS invoices_customer_idx ON invoices (customer_id, created_at DESC);
CREATE INDEX IF NOT EXISTS invoices_lhdn_idx     ON invoices (lhdn_document_uuid);
CREATE INDEX IF NOT EXISTS invoices_batch_idx    ON invoices (batch_id);

CREATE TABLE IF NOT EXISTS validation_errors (
  id bigserial PRIMARY KEY,
  invoice_id uuid NOT NULL REFERENCES invoices(id),
  stage text NOT NULL CHECK (stage IN ('TRANSFORM','VALIDATE','LHDN')),
  rule_set_version text,
  rule_code text NOT NULL,
  severity text NOT NULL DEFAULT 'ERROR',
  field_path text,
  expected text,
  actual text,
  message text NOT NULL,
  resolved_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS validation_errors_pattern_idx
  ON validation_errors (rule_code, field_path, created_at DESC);

CREATE TABLE IF NOT EXISTS submissions (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  entity_id uuid NOT NULL REFERENCES entities(id),
  status text NOT NULL CHECK (status IN ('PREPARED','SENDING','UNKNOWN','SUBMITTED','COMPLETE','FAILED')),
  doc_count int NOT NULL,
  request_hash text NOT NULL,
  lhdn_submission_uid text,
  attempts int NOT NULL DEFAULT 0,
  last_error text,
  prepared_at timestamptz NOT NULL DEFAULT now(),
  sent_at timestamptz,
  completed_at timestamptz
);

CREATE TABLE IF NOT EXISTS submission_items (
  submission_id uuid NOT NULL REFERENCES submissions(id),
  invoice_id uuid NOT NULL REFERENCES invoices(id),
  code_number text NOT NULL,
  lhdn_document_uuid text,
  intake_status text,
  final_status text,
  errors jsonb,
  PRIMARY KEY (submission_id, invoice_id)
);

CREATE TABLE IF NOT EXISTS audit_events (
  id bigserial PRIMARY KEY,
  entity_id uuid NOT NULL,
  invoice_id uuid,
  seq int NOT NULL,
  event_type text NOT NULL,
  from_status text,
  to_status text,
  actor text NOT NULL,
  payload jsonb NOT NULL DEFAULT '{}'::jsonb,
  prev_hash text NOT NULL,
  hash text NOT NULL,
  trace_id text,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (invoice_id, seq)
);

CREATE OR REPLACE FUNCTION audit_block_mutation() RETURNS trigger AS $$
BEGIN
  RAISE EXCEPTION 'audit_events is append-only';
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS audit_no_update ON audit_events;
CREATE TRIGGER audit_no_update BEFORE UPDATE OR DELETE ON audit_events
  FOR EACH ROW EXECUTE FUNCTION audit_block_mutation();

CREATE TABLE IF NOT EXISTS audit_checkpoints (
  entity_id uuid NOT NULL,
  day date NOT NULL,
  last_event_id bigint NOT NULL,
  root_hash text NOT NULL,
  PRIMARY KEY (entity_id, day)
);

CREATE TABLE IF NOT EXISTS outbox (
  id bigserial PRIMARY KEY,
  entity_id uuid NOT NULL,
  aggregate_id uuid NOT NULL,
  topic text NOT NULL,
  payload jsonb NOT NULL,
  status text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','SENT','DEAD')),
  attempts int NOT NULL DEFAULT 0,
  next_attempt_at timestamptz NOT NULL DEFAULT now(),
  last_error text,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS outbox_due_idx ON outbox (next_attempt_at) WHERE status = 'PENDING';

CREATE TABLE IF NOT EXISTS webhook_endpoints (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  entity_id uuid NOT NULL REFERENCES entities(id),
  url text NOT NULL,
  secret_ref text NOT NULL,
  active boolean NOT NULL DEFAULT true
);

CREATE TABLE IF NOT EXISTS rule_sets (
  version text PRIMARY KEY,
  status text NOT NULL CHECK (status IN ('DRAFT','ACTIVE','RETIRED')),
  effective_from date NOT NULL,
  definition jsonb NOT NULL,
  created_by text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS users (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  email text NOT NULL UNIQUE,
  role text NOT NULL CHECK (role IN ('FINANCE','SUPPORT','SRE','AUDITOR','ADMIN')),
  entity_ids uuid[] NOT NULL,
  active boolean NOT NULL DEFAULT true
);

-- Defense in depth: optional least-privilege role setup for production deployments
-- REVOKE UPDATE, DELETE ON audit_events FROM PUBLIC;
