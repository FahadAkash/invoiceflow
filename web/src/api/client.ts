export type Role = "FINANCE" | "SUPPORT" | "SRE" | "AUDITOR" | "ADMIN";

export interface Session {
  accessToken: string;
  email: string;
  role: Role;
  entityIds: string[];
}

export interface Invoice {
  id: string;
  entityId: string;
  batchId?: string;
  sourceSystem: string;
  sourceTxnId: string;
  documentType: string;
  version: number;
  invoiceNumber?: string;
  status: string;
  lhdnDocumentUuid?: string;
  lhdnLongId?: string;
  pdfStatus: string;
  notifyStatus: string;
  traceId?: string;
  updatedAt: string;
  canonical?: {
    invoiceNumber: string;
    issueDate: string;
    currency: string;
    supplier: { tin: string; name?: string };
    customer: { externalId?: string; tin: string; name?: string };
    lines: Array<{
      lineNo: number;
      description: string;
      quantity: string;
      unitPrice: string;
      taxCategory: string;
      taxRate: string;
      taxAmount: string;
      lineTotal: string;
    }>;
    totals: { net: string; tax: string; gross: string };
  };
}

export interface ValidationError {
  id: number;
  stage: string;
  ruleSetVersion?: string;
  ruleCode: string;
  severity: string;
  fieldPath?: string;
  expected?: string;
  actual?: string;
  message: string;
}

export interface AuditEvent {
  seq: number;
  eventType: string;
  from?: string;
  to?: string;
  actor: string;
  hash: string;
  prevHash: string;
  createdAt: string;
  payload: Record<string, unknown>;
}

export interface AIInvestigation {
  id: string;
  status: string;
  model: string;
  promptVersion: string;
  tokensIn: number;
  tokensOut: number;
  feedback?: string;
  output?: {
    summary: string;
    rootCauses: Array<{
      ruleCode: string;
      fieldPath: string;
      explanation: string;
      confidence: string;
      evidence: Array<{ fieldPath: string; source: string; value: string }>;
    }>;
    suggestedActions: Array<{
      action: string;
      ownerRole: string;
      proposedPatch?: { fieldPath: string; newValue: string };
      dryRun?: { applied: boolean; outcome: string; remainingErrors: number };
    }>;
    needsHuman: boolean;
    unknowns?: string[];
  };
}

export interface AIPattern {
  id: string;
  stage: string;
  ruleCode: string;
  fieldPath?: string;
  sourceSystem?: string;
  occurrenceCount: number;
  status: string;
  firstSeen: string;
  lastSeen: string;
}

const API_BASE = "/api/v1";

export async function apiFetch<T>(path: string, token?: string, init?: RequestInit): Promise<T> {
  const headers = new Headers(init?.headers);
  if (token) headers.set("Authorization", `Bearer ${token}`);
  if (!headers.has("Content-Type") && init?.body) headers.set("Content-Type", "application/json");
  const resp = await fetch(`${API_BASE}${path}`, { ...init, headers });
  if (!resp.ok) {
    const errText = await resp.text();
    throw new Error(errText || `HTTP ${resp.status}`);
  }
  return resp.json() as Promise<T>;
}

export async function loginPersona(email: string, role: Role): Promise<Session> {
  return apiFetch<Session>("/auth/token", undefined, {
    method: "POST",
    body: JSON.stringify({ email, role })
  });
}
