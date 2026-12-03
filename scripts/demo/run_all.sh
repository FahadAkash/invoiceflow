#!/usr/bin/env bash
set -euo pipefail

API_URL="${API_URL:-http://localhost:8080}"
MOCK_SAP="${MOCK_SAP:-http://localhost:8091}"
MOCK_LHDN="${MOCK_LHDN:-http://localhost:8090}"

echo "=== InvoiceFlow + InvoiceIQ Demo Suite (S1 - S7) ==="
TOKEN=$(curl -sS -X POST "$API_URL/api/v1/auth/token" -H "Content-Type: application/json" \
  -d '{"email":"finance@demo.invoiceflow.local","role":"FINANCE"}' | python3 -c "import sys,json;print(json.load(sys.stdin)['accessToken'])")

echo "[S1] Generating synthetic batch via Mock SAP..."
curl -sS -X POST "$MOCK_SAP/admin/generate" -H "Content-Type: application/json" \
  -d '{"count":50,"batchRef":"DEMO-S1","defectRate":0.1,"includeAdversary":true}' | head -c 300; echo ""

echo "[S2] Replaying identical batch to demonstrate duplicate prevention..."
curl -sS -X POST "$API_URL/api/v1/invoices:batch" -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"entityId":"6f1d2c9e-0000-4000-8000-000000000001","sourceSystem":"SAP","batchRef":"DEMO-S2","records":[{"txnId":"S2-1","payload":{"billDocNo":"INV-S2-1","custId":"C102","custTin":"IG0000000001","postingDate":"20261202","curr":"MYR","items":[{"text":"Plan","qty":1,"price":"100.00","taxCode":"SST6"}]}}]}'
echo ""

echo "[S3/S4/S7] Fault injection presets ready at $MOCK_LHDN/admin/faults."
echo "Open Web Portals at http://localhost:3000 and Grafana at http://localhost:3001"
