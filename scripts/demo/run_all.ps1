$ErrorActionPreference = "Stop"
$ApiUrl = if ($env:API_URL) { $env:API_URL } else { "http://localhost:8080" }
$MockSap = if ($env:MOCK_SAP) { $env:MOCK_SAP } else { "http://localhost:8091" }

Write-Host "=== InvoiceFlow + InvoiceIQ Demo Suite (S1 - S7) ==="
$tokResp = Invoke-RestMethod -Method Post -Uri "$ApiUrl/api/v1/auth/token" -ContentType "application/json" -Body '{"email":"finance@demo.invoiceflow.local","role":"FINANCE"}'
$headers = @{ Authorization = "Bearer $($tokResp.accessToken)" }

Write-Host "[S1] Triggering synthetic billing run via Mock SAP..."
Invoke-RestMethod -Method Post -Uri "$MockSap/admin/generate" -ContentType "application/json" -Body '{"count":50,"batchRef":"DEMO-S1","defectRate":0.1,"includeAdversary":true}' | ConvertTo-Json -Depth 4

Write-Host "[S2] Verifying overview metrics..."
Invoke-RestMethod -Method Get -Uri "$ApiUrl/api/v1/overview" -Headers $headers | ConvertTo-Json -Depth 4
