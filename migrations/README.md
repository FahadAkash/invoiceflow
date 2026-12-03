# Database Migrations & Scale Path

## Migration Policy (Section 14.3)

- **Forward-only, Expand-and-Contract**: Schema migrations must be additive so old and new application binaries can coexist safely during rolling deploys.
- **No Destructive Edits to Audit Events**: The application database role must never hold `UPDATE` or `DELETE` privileges on `audit_events`; the `audit_no_update` trigger provides a second defense line.

## Scale Path: Monthly Partitioning (Section 9.3)

At ~10M invoices/month (~80M `audit_events`/month), partition `invoices`, `audit_events`, and `validation_errors` by month on `created_at`.

Because PostgreSQL requires the partition key inside all unique constraints on partitioned tables, move business-key deduplication into a compact unpartitioned lookup table inserted in the same transaction:

```sql
CREATE TABLE invoice_keys (
  entity_id uuid NOT NULL,
  source_system text NOT NULL,
  source_txn_id text NOT NULL,
  document_type text NOT NULL,
  version int NOT NULL,
  invoice_id uuid NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (entity_id, source_system, source_txn_id, document_type, version)
);
```
