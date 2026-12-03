---
name: lhdn-ubl-and-rules
description: >-
  Guides source-to-canonical YAML mapping, versioned JSON rule sets, the 19-code error catalog,
  mandatory golden fixture gating, canonical UBL 2.1 JSON/XML generation, SHA-256 hashing,
  and MyInvois QR code formatting. Use when editing internal/transform, internal/rules, or internal/ubl.
---

# LHDN Mapping, Rule Engine & UBL Builder

Reference: `docs/PROJECT_SPECIFICATION.md` Sections 9.2, 9.4, 10.5.2–10.5.4, 10.5.9.

## 1. Canonical Model & Decimal Money

- Represent money exclusively with `domain.Money` (`shopspring/decimal`). Never convert prices or taxes to `float64`.
- Free-text fields (e.g., `lines[].description`) remain raw in `canonical` and are only wrapped in `<data>` tags during InvoiceIQ redaction.

## 2. Deterministic YAML Mapper (`internal/transform/`)

- Versioned mappings live in `internal/transform/mappings/*.yaml` (e.g., `sap-v3.yaml`).
- Emit `MAPPING_FIELD_MISSING` when a required source path is missing and `MAPPING_TYPE_INVALID` when date/decimal parsing fails.

## 3. Versioned JSON Rule Engine (`internal/rules/`)

- Supported rule operators (fixed set — never execute dynamic SQL):
  `required`, `regex`, `enum`, `sum_equals` (with tolerance), `date_window` (UTC+8 Malaysia billing window aware), `lookup_match` (customer master TIN lookup), `unique` (invoice number per entity/document type).
- **No Short-Circuiting**: Always evaluate every rule in the active rule set so operators see all errors at once.
- **Activation Gate**: `ActivateRuleSet` MUST verify that every rule in `definition` has at least one passing and one failing golden fixture and that all pass the test harness.
- All error codes MUST align with the 19 codes in Section 9.4 (`MAPPING_*`, `TIN_*`, `TAX_*`, `LINE_TOTAL_MISMATCH`, `TAX_TOTAL_MISMATCH`, `GROSS_TOTAL_MISMATCH`, `CURRENCY_UNSUPPORTED`, `DATE_*`, `DUPLICATE_INVOICE_NUMBER`, `CODE_LIST_INVALID`, `LHDN_*`).

## 4. UBL 2.1 Builder & Hashing (`internal/ubl/`)

- Build deterministic UBL 2.1 JSON (canonical sorted keys) and XML representations from canonical model.
- Compute SHA-256 over canonical serialized JSON (`ubl_hash`). Repeated builds of the same invoice MUST produce byte-identical hashes.
- Store at `ubl/{entity}/{yyyy}/{mm}/{hash}.json`.
- Note: Mock LHDN models MyInvois contract shape; never claim official LHDN production certification without verifying against `https://sdk.myinvois.hasil.gov.my/`.

## Verification

```bash
go test -race ./internal/transform/... ./internal/rules/... ./internal/ubl/... ./internal/pdf/...
```
