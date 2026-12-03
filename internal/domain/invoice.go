package domain

import "time"

type DocumentType string

const (
	DocTypeInvoice    DocumentType = "INVOICE"
	DocTypeCreditNote DocumentType = "CREDIT_NOTE"
	DocTypeDebitNote  DocumentType = "DEBIT_NOTE"
)

type Party struct {
	ExternalID string `json:"externalId,omitempty"`
	TIN        string `json:"tin"`
	Name       string `json:"name,omitempty"`
}

type LineItem struct {
	LineNo      int    `json:"lineNo"`
	Description string `json:"description"`
	Quantity    string `json:"quantity"`
	UnitPrice   string `json:"unitPrice"`
	TaxCategory string `json:"taxCategory"`
	TaxRate     string `json:"taxRate"`
	TaxAmount   string `json:"taxAmount"`
	LineTotal   string `json:"lineTotal"`
}

type Totals struct {
	Net   string `json:"net"`
	Tax   string `json:"tax"`
	Gross string `json:"gross"`
}

type SourceRef struct {
	System   string `json:"system"`
	TxnID    string `json:"txnId"`
	BatchRef string `json:"batchRef"`
}

// CanonicalInvoice is the single internal invoice shape mapped from any source system (Section 9.2).
type CanonicalInvoice struct {
	DocumentType      DocumentType `json:"documentType"`
	InvoiceNumber     string       `json:"invoiceNumber"`
	IssueDate         string       `json:"issueDate"`
	Currency          string       `json:"currency"`
	Supplier          Party        `json:"supplier"`
	Customer          Party        `json:"customer"`
	Lines             []LineItem   `json:"lines"`
	Totals            Totals       `json:"totals"`
	Source            SourceRef    `json:"source"`
	OriginalInvoiceID string       `json:"originalInvoiceId,omitempty"`
}

type Invoice struct {
	ID               string            `json:"id"`
	EntityID         string            `json:"entityId"`
	BatchID          string            `json:"batchId,omitempty"`
	SourceSystem     string            `json:"sourceSystem"`
	SourceTxnID      string            `json:"sourceTxnId"`
	DocumentType     DocumentType      `json:"documentType"`
	Version          int               `json:"version"`
	ParentInvoiceID  string            `json:"parentInvoiceId,omitempty"`
	InvoiceNumber    string            `json:"invoiceNumber,omitempty"`
	CustomerID       string            `json:"customerId,omitempty"`
	RawObjectKey     string            `json:"rawObjectKey"`
	RawHash          string            `json:"rawHash"`
	Canonical        *CanonicalInvoice `json:"canonical,omitempty"`
	MappingVersion   string            `json:"mappingVersion,omitempty"`
	RuleSetVersion   string            `json:"ruleSetVersion,omitempty"`
	Status           Status            `json:"status"`
	StatusReason     string            `json:"statusReason,omitempty"`
	UBLObjectKey     string            `json:"ublObjectKey,omitempty"`
	UBLHash          string            `json:"ublHash,omitempty"`
	SubmissionID     string            `json:"submissionId,omitempty"`
	LHDNDocumentUUID string            `json:"lhdnDocumentUuid,omitempty"`
	LHDNLongID       string            `json:"lhdnLongId,omitempty"`
	PDFStatus        string            `json:"pdfStatus"`
	PDFObjectKey     string            `json:"pdfObjectKey,omitempty"`
	NotifyStatus     string            `json:"notifyStatus"`
	TraceID          string            `json:"traceId,omitempty"`
	RowVersion       int               `json:"rowVersion"`
	CreatedAt        time.Time         `json:"createdAt"`
	UpdatedAt        time.Time         `json:"updatedAt"`
}

type ValidationError struct {
	ID             int64      `json:"id,omitempty"`
	InvoiceID      string     `json:"invoiceId"`
	Stage          string     `json:"stage"`
	RuleSetVersion string     `json:"ruleSetVersion,omitempty"`
	RuleCode       string     `json:"ruleCode"`
	Severity       string     `json:"severity"`
	FieldPath      string     `json:"fieldPath,omitempty"`
	Expected       string     `json:"expected,omitempty"`
	Actual         string     `json:"actual,omitempty"`
	Message        string     `json:"message"`
	ResolvedAt     *time.Time `json:"resolvedAt,omitempty"`
	CreatedAt      time.Time  `json:"createdAt"`
}
