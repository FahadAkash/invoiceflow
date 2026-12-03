package ubl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hibiken/asynq"

	"invoiceflow/internal/domain"
	"invoiceflow/internal/obs"
	"invoiceflow/internal/queue"
	"invoiceflow/internal/store"
	"invoiceflow/internal/store/objectstore"
)

// UBLJSON models MyInvois-shaped UBL 2.1 JSON with fixed field ordering for deterministic hashing.
type UBLJSON struct {
	SchemaVersion string       `json:"_D"`
	Invoice       []UBLInvoice `json:"Invoice"`
}

type UBLInvoice struct {
	ID                       []TextVal       `json:"ID"`
	IssueDate                []TextVal       `json:"IssueDate"`
	IssueTime                []TextVal       `json:"IssueTime"`
	InvoiceTypeCode          []TypeCodeVal   `json:"InvoiceTypeCode"`
	DocumentCurrencyCode     []TextVal       `json:"DocumentCurrencyCode"`
	AccountingSupplierParty  []PartyWrap     `json:"AccountingSupplierParty"`
	AccountingCustomerParty  []PartyWrap     `json:"AccountingCustomerParty"`
	TaxTotal                 []TaxTotal      `json:"TaxTotal"`
	LegalMonetaryTotal       []MonetaryTotal `json:"LegalMonetaryTotal"`
	InvoiceLine              []UBLInvoiceLn  `json:"InvoiceLine"`
}

type TextVal struct {
	Value string `json:"_"`
}

type TypeCodeVal struct {
	Value       string `json:"_"`
	ListVersion string `json:"listVersionID"`
}

type PartyWrap struct {
	Party []PartyBody `json:"Party"`
}

type PartyBody struct {
	PartyIdentification []PartyIDWrap `json:"PartyIdentification"`
	PartyLegalEntity    []LegalEntity `json:"PartyLegalEntity"`
}

type PartyIDWrap struct {
	ID []SchemeID `json:"ID"`
}

type SchemeID struct {
	Value    string `json:"_"`
	SchemeID string `json:"schemeID"`
}

type LegalEntity struct {
	RegistrationName []TextVal `json:"RegistrationName"`
}

type TaxTotal struct {
	TaxAmount []CurrencyAmount `json:"TaxAmount"`
}

type CurrencyAmount struct {
	Value      string `json:"_"`
	CurrencyID string `json:"currencyID"`
}

type MonetaryTotal struct {
	TaxExclusiveAmount []CurrencyAmount `json:"TaxExclusiveAmount"`
	TaxInclusiveAmount []CurrencyAmount `json:"TaxInclusiveAmount"`
	PayableAmount      []CurrencyAmount `json:"PayableAmount"`
}

type UBLInvoiceLn struct {
	ID                  []TextVal        `json:"ID"`
	InvoicedQuantity    []TextVal        `json:"InvoicedQuantity"`
	LineExtensionAmount []CurrencyAmount `json:"LineExtensionAmount"`
	Item                []UBLItem        `json:"Item"`
}

type UBLItem struct {
	Description []TextVal `json:"Description"`
}

// BuildOutput holds deterministic JSON/XML bytes and SHA-256 hex digest.
type BuildOutput struct {
	JSONBytes []byte
	XMLBytes  []byte
	SHA256    string
}

func docTypeCode(dt domain.DocumentType) string {
	switch dt {
	case domain.DocTypeCreditNote:
		return "02"
	case domain.DocTypeDebitNote:
		return "03"
	default:
		return "01"
	}
}

// Build serializes a CanonicalInvoice into deterministic UBL 2.1 JSON and XML + SHA-256 hash.
func Build(c domain.CanonicalInvoice) (BuildOutput, error) {
	if c.InvoiceNumber == "" || c.Currency == "" || len(c.Lines) == 0 {
		return BuildOutput{}, fmt.Errorf("canonical invoice incomplete for UBL build")
	}

	var ublLines []UBLInvoiceLn
	for _, ln := range c.Lines {
		ublLines = append(ublLines, UBLInvoiceLn{
			ID:                  []TextVal{{Value: fmt.Sprintf("%d", ln.LineNo)}},
			InvoicedQuantity:    []TextVal{{Value: ln.Quantity}},
			LineExtensionAmount: []CurrencyAmount{{Value: ln.LineTotal, CurrencyID: c.Currency}},
			Item:                []UBLItem{{Description: []TextVal{{Value: ln.Description}}}},
		})
	}

	doc := UBLJSON{
		SchemaVersion: "urn:oasis:names:specification:ubl:schema:xsd:Invoice-2",
		Invoice: []UBLInvoice{
			{
				ID:                   []TextVal{{Value: c.InvoiceNumber}},
				IssueDate:            []TextVal{{Value: c.IssueDate}},
				IssueTime:            []TextVal{{Value: "00:00:00Z"}},
				InvoiceTypeCode:      []TypeCodeVal{{Value: docTypeCode(c.DocumentType), ListVersion: "1.1"}},
				DocumentCurrencyCode: []TextVal{{Value: c.Currency}},
				AccountingSupplierParty: []PartyWrap{{
					Party: []PartyBody{{
						PartyIdentification: []PartyIDWrap{{ID: []SchemeID{{Value: c.Supplier.TIN, SchemeID: "TIN"}}}},
						PartyLegalEntity:    []LegalEntity{{RegistrationName: []TextVal{{Value: c.Supplier.Name}}}},
					}},
				}},
				AccountingCustomerParty: []PartyWrap{{
					Party: []PartyBody{{
						PartyIdentification: []PartyIDWrap{{ID: []SchemeID{{Value: c.Customer.TIN, SchemeID: "TIN"}}}},
						PartyLegalEntity:    []LegalEntity{{RegistrationName: []TextVal{{Value: c.Customer.Name}}}},
					}},
				}},
				TaxTotal: []TaxTotal{{TaxAmount: []CurrencyAmount{{Value: c.Totals.Tax, CurrencyID: c.Currency}}}},
				LegalMonetaryTotal: []MonetaryTotal{{
					TaxExclusiveAmount: []CurrencyAmount{{Value: c.Totals.Net, CurrencyID: c.Currency}},
					TaxInclusiveAmount: []CurrencyAmount{{Value: c.Totals.Gross, CurrencyID: c.Currency}},
					PayableAmount:      []CurrencyAmount{{Value: c.Totals.Gross, CurrencyID: c.Currency}},
				}},
				InvoiceLine: ublLines,
			},
		},
	}

	jsonBytes, err := json.Marshal(doc)
	if err != nil {
		return BuildOutput{}, err
	}
	xmlBytes, err := buildXML(c)
	if err != nil {
		return BuildOutput{}, err
	}
	sum := sha256.Sum256(jsonBytes)
	return BuildOutput{
		JSONBytes: jsonBytes,
		XMLBytes:  xmlBytes,
		SHA256:    hex.EncodeToString(sum[:]),
	}, nil
}

type xmlInvoice struct {
	XMLName      xml.Name `xml:"Invoice"`
	Xmlns        string   `xml:"xmlns,attr"`
	ID           string   `xml:"ID"`
	IssueDate    string   `xml:"IssueDate"`
	TypeCode     string   `xml:"InvoiceTypeCode"`
	CurrencyCode string   `xml:"DocumentCurrencyCode"`
	SupplierTIN  string   `xml:"AccountingSupplierParty>Party>PartyIdentification>ID"`
	CustomerTIN  string   `xml:"AccountingCustomerParty>Party>PartyIdentification>ID"`
	NetAmount    string   `xml:"LegalMonetaryTotal>TaxExclusiveAmount"`
	TaxAmount    string   `xml:"TaxTotal>TaxAmount"`
	GrossAmount  string   `xml:"LegalMonetaryTotal>PayableAmount"`
}

func buildXML(c domain.CanonicalInvoice) ([]byte, error) {
	doc := xmlInvoice{
		Xmlns:        "urn:oasis:names:specification:ubl:schema:xsd:Invoice-2",
		ID:           c.InvoiceNumber,
		IssueDate:    c.IssueDate,
		TypeCode:     docTypeCode(c.DocumentType),
		CurrencyCode: c.Currency,
		SupplierTIN:  c.Supplier.TIN,
		CustomerTIN:  c.Customer.TIN,
		NetAmount:    c.Totals.Net,
		TaxAmount:    c.Totals.Tax,
		GrossAmount:  c.Totals.Gross,
	}
	b, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), b...), nil
}

// Handler builds UBL documents and moves VALIDATED -> READY_TO_SUBMIT.
type Handler struct {
	Repo    store.Repository
	Objects objectstore.ObjectStore
	Metrics *obs.Metrics
}

func (h *Handler) ProcessTask(ctx context.Context, t *asynq.Task) error {
	var p queue.InvoicePayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("decode build payload: %w", asynq.SkipRetry)
	}
	return h.HandleInvoice(ctx, p.InvoiceID)
}

func (h *Handler) HandleInvoice(ctx context.Context, invoiceID string) error {
	inv, err := h.Repo.GetInvoice(ctx, invoiceID, nil)
	if err != nil {
		return err
	}
	if inv.Status.AtOrPast(domain.StatusReadyToSubmit) {
		return nil
	}
	if inv.Status != domain.StatusValidated || inv.Canonical == nil {
		return nil
	}
	out, err := Build(*inv.Canonical)
	if err != nil {
		return fmt.Errorf("build UBL: %w", asynq.SkipRetry)
	}
	now := time.Now().UTC()
	jsonKey := fmt.Sprintf("ubl/%s/%04d/%02d/%s.json", inv.EntityID, now.Year(), int(now.Month()), out.SHA256)
	xmlKey := strings.TrimSuffix(jsonKey, ".json") + ".xml"
	if err := h.Objects.Put(ctx, jsonKey, out.JSONBytes, "application/json"); err != nil {
		return err
	}
	if err := h.Objects.Put(ctx, xmlKey, out.XMLBytes, "application/xml"); err != nil {
		return err
	}

	err = h.Repo.Transition(ctx, store.TransitionParams{
		InvoiceID:    inv.ID,
		From:         domain.StatusValidated,
		To:           domain.StatusReadyToSubmit,
		Actor:        "worker:build",
		EventType:    "UBL_BUILT",
		TraceID:      inv.TraceID,
		UBLObjectKey: jsonKey,
		UBLHash:      out.SHA256,
		Payload:      map[string]any{"ublHash": out.SHA256, "objectKey": jsonKey},
	})
	if errors.Is(err, store.ErrStale) {
		cur, gerr := h.Repo.GetInvoice(ctx, inv.ID, nil)
		if gerr == nil && cur.Status.AtOrPast(domain.StatusReadyToSubmit) {
			return nil
		}
		return store.ErrStale
	}
	if err == nil && h.Metrics != nil {
		h.Metrics.StateTransitions.WithLabelValues(string(domain.StatusValidated), string(domain.StatusReadyToSubmit)).Inc()
	}
	return err
}
