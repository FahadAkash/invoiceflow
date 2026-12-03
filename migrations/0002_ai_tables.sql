-- Migration 0002: InvoiceIQ AI Exception Investigation Tables (Section 12.8)

CREATE TABLE IF NOT EXISTS ai_investigations (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  entity_id uuid NOT NULL REFERENCES entities(id),
  invoice_id uuid NOT NULL REFERENCES invoices(id),
  pattern_id uuid,
  trigger text NOT NULL CHECK (trigger IN ('AUTO','MANUAL')),
  status text NOT NULL CHECK (status IN ('PENDING','DONE','FALLBACK','FAILED')),
  model text,
  prompt_version text NOT NULL,
  input_hash text NOT NULL,
  context_snapshot_key text,
  output jsonb,
  verification jsonb,
  tokens_in int NOT NULL DEFAULT 0,
  tokens_out int NOT NULL DEFAULT 0,
  latency_ms int NOT NULL DEFAULT 0,
  feedback text CHECK (feedback IN ('HELPFUL','NOT_HELPFUL')),
  feedback_comment text,
  created_by text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS ai_inv_invoice_idx ON ai_investigations (invoice_id, created_at DESC);
CREATE INDEX IF NOT EXISTS ai_inv_hash_idx ON ai_investigations (input_hash);

CREATE TABLE IF NOT EXISTS ai_patterns (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  entity_id uuid NOT NULL REFERENCES entities(id),
  pattern_key text NOT NULL,
  stage text NOT NULL,
  rule_code text NOT NULL,
  field_path text,
  source_system text,
  first_seen timestamptz NOT NULL,
  last_seen timestamptz NOT NULL,
  occurrence_count int NOT NULL DEFAULT 0,
  status text NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN','ACKNOWLEDGED','RESOLVED')),
  explanation jsonb,
  UNIQUE (entity_id, pattern_key)
);
