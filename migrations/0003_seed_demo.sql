-- Migration 0003: Synthetic Demo Seed Data (Section 14.4)
-- Synthetic entities, customers, rule set, users, and mock SAP webhook target.

INSERT INTO entities (id, legal_name, tin, config)
VALUES (
  '6f1d2c9e-0000-4000-8000-000000000001',
  'Demo Telco Sdn Bhd',
  'C0000000001',
  '{"country":"MY","timezone":"Asia/Kuala_Lumpur","currency":"MYR","synthetic":true}'::jsonb
)
ON CONFLICT (id) DO NOTHING;

INSERT INTO customers (entity_id, external_id, name, tin, email)
VALUES
  ('6f1d2c9e-0000-4000-8000-000000000001', 'C101', 'Ahmad Telecom Trading', 'IG0000000101', 'billing@ahmad-demo.example'),
  ('6f1d2c9e-0000-4000-8000-000000000001', 'C102', 'Demo Customer Sdn Bhd', 'IG0000000001', 'ap@demo-customer.example'),
  ('6f1d2c9e-0000-4000-8000-000000000001', 'C103', 'KL Fiber Logistics', 'C0000000103', 'finance@klfiber.example'),
  ('6f1d2c9e-0000-4000-8000-000000000001', 'C104', 'Penang Digital Retail', 'IG0000000104', 'accounts@penangretail.example')
ON CONFLICT (entity_id, external_id) DO NOTHING;

INSERT INTO webhook_endpoints (id, entity_id, url, secret_ref, active)
VALUES (
  'a1000000-0000-4000-8000-000000000001',
  '6f1d2c9e-0000-4000-8000-000000000001',
  'http://mock-sap:8091/webhooks/invoiceflow',
  'env:SAP_WEBHOOK_SECRET',
  true
)
ON CONFLICT (id) DO NOTHING;

INSERT INTO users (email, role, entity_ids, active)
VALUES
  ('finance@demo.invoiceflow.local', 'FINANCE', ARRAY['6f1d2c9e-0000-4000-8000-000000000001']::uuid[], true),
  ('support@demo.invoiceflow.local', 'SUPPORT', ARRAY['6f1d2c9e-0000-4000-8000-000000000001']::uuid[], true),
  ('sre@demo.invoiceflow.local', 'SRE', ARRAY['6f1d2c9e-0000-4000-8000-000000000001']::uuid[], true),
  ('auditor@demo.invoiceflow.local', 'AUDITOR', ARRAY['6f1d2c9e-0000-4000-8000-000000000001']::uuid[], true),
  ('admin@demo.invoiceflow.local', 'ADMIN', ARRAY['6f1d2c9e-0000-4000-8000-000000000001']::uuid[], true)
ON CONFLICT (email) DO NOTHING;

INSERT INTO rule_sets (version, status, effective_from, definition, created_by)
VALUES (
  '2026-12-01.1',
  'ACTIVE',
  '2026-12-01',
  '{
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
  }'::jsonb,
  'seed'
)
ON CONFLICT (version) DO NOTHING;
