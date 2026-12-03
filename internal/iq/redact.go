package iq

import (
	"fmt"
	"regexp"
	"strings"

	"invoiceflow/internal/domain"
	"invoiceflow/internal/store"
)

type RedactedResult struct {
	Context       ContextPackage
	PromptPayload map[string]any
	TokenToRaw    map[string]string
}

var (
	emailRE = regexp.MustCompile(`[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}`)
	phoneRE = regexp.MustCompile(`\+?[0-9][0-9\-\s]{7,15}`)
)

// Redact removes PII (names, emails, phones, addresses, TINs) and wraps free text in <data> tags (Section 12.4).
func Redact(
	inv domain.Invoice,
	errs []domain.ValidationError,
	cust *store.Customer,
	ruleDescs map[string]string,
	similarCount int,
) RedactedResult {
	rawToTok := make(map[string]string)
	tokToRaw := make(map[string]string)
	custSeq := 0
	tinSeq := 0

	tokCust := func(val string) string {
		val = strings.TrimSpace(val)
		if val == "" {
			return ""
		}
		if t, ok := rawToTok["C:"+val]; ok {
			return t
		}
		custSeq++
		t := fmt.Sprintf("CUSTOMER_%d", custSeq)
		rawToTok["C:"+val] = t
		tokToRaw[t] = val
		return t
	}
	tokTIN := func(val string) string {
		val = strings.TrimSpace(val)
		if val == "" {
			return ""
		}
		if t, ok := rawToTok["T:"+val]; ok {
			return t
		}
		tinSeq++
		t := fmt.Sprintf("TIN_%d", tinSeq)
		rawToTok["T:"+val] = t
		tokToRaw[t] = val
		return t
	}

	facts := make(map[string]string)
	ruleCodes := make(map[string]bool)

	var canonView map[string]any
	if inv.Canonical != nil {
		c := inv.Canonical
		supTIN := tokTIN(c.Supplier.TIN)
		supName := tokCust(c.Supplier.Name)
		custTIN := tokTIN(c.Customer.TIN)
		custName := tokCust(c.Customer.Name)

		facts["canonical:invoiceNumber"] = c.InvoiceNumber
		facts["canonical:issueDate"] = c.IssueDate
		facts["canonical:currency"] = c.Currency
		facts["canonical:customer.externalId"] = c.Customer.ExternalID
		facts["canonical:customer.tin"] = custTIN
		facts["canonical:totals.net"] = c.Totals.Net
		facts["canonical:totals.tax"] = c.Totals.Tax
		facts["canonical:totals.gross"] = c.Totals.Gross

		var linesView []map[string]any
		for i, ln := range c.Lines {
			safeDesc := WrapUntrusted(scrubInlinePII(ln.Description))
			facts[fmt.Sprintf("canonical:lines[%d].taxCategory", i)] = ln.TaxCategory
			facts[fmt.Sprintf("canonical:lines[%d].taxAmount", i)] = ln.TaxAmount
			facts[fmt.Sprintf("canonical:lines[%d].lineTotal", i)] = ln.LineTotal
			linesView = append(linesView, map[string]any{
				"lineNo":      ln.LineNo,
				"description": safeDesc,
				"quantity":    ln.Quantity,
				"unitPrice":   ln.UnitPrice,
				"taxCategory": ln.TaxCategory,
				"taxRate":     ln.TaxRate,
				"taxAmount":   ln.TaxAmount,
				"lineTotal":   ln.LineTotal,
			})
		}
		canonView = map[string]any{
			"documentType":  c.DocumentType,
			"invoiceNumber": c.InvoiceNumber,
			"issueDate":     c.IssueDate,
			"currency":      c.Currency,
			"supplier":      map[string]string{"tin": supTIN, "name": supName},
			"customer":      map[string]string{"externalId": c.Customer.ExternalID, "tin": custTIN, "name": custName},
			"lines":         linesView,
			"totals":        c.Totals,
		}
	}

	var custView map[string]string
	if cust != nil {
		masterTIN := tokTIN(cust.TIN)
		masterName := tokCust(cust.Name)
		facts["customer_master:customer.tin"] = masterTIN
		facts["customer_master:customer.externalId"] = cust.ExternalID
		custView = map[string]string{
			"externalId": cust.ExternalID,
			"name":       masterName,
			"tin":        masterTIN,
		}
	}

	var errViews []map[string]any
	for _, ve := range errs {
		ruleCodes[ve.RuleCode] = true
		exp := ve.Expected
		act := ve.Actual
		// Pseudonymize TIN values inside error expected/actual fields so tokens match facts cleanly.
		if strings.Contains(strings.ToLower(ve.FieldPath), "tin") || strings.Contains(ve.RuleCode, "TIN") {
			if exp != "" && !strings.Contains(exp, "(") {
				exp = tokTIN(exp)
			}
			if act != "" {
				act = tokTIN(act)
			}
		}
		if ve.Stage == "LHDN" {
			facts["lhdn:"+ve.FieldPath] = act
		}
		errViews = append(errViews, map[string]any{
			"stage":          ve.Stage,
			"ruleCode":       ve.RuleCode,
			"fieldPath":      ve.FieldPath,
			"expected":       exp,
			"actual":         act,
			"message":        ve.Message,
			"ruleDefinition": ruleDescs[ve.RuleCode],
		})
	}

	payload := map[string]any{
		"invoiceId":           inv.ID,
		"status":              inv.Status,
		"sourceSystem":        inv.SourceSystem,
		"ruleSetVersion":      inv.RuleSetVersion,
		"canonical":           canonView,
		"customerMaster":      custView,
		"errors":              errViews,
		"similarLast7Days":    similarCount,
		"availableFactsIndex": facts,
	}

	return RedactedResult{
		Context:       ContextPackage{RuleCodes: ruleCodes, Facts: facts},
		PromptPayload: payload,
		TokenToRaw:    tokToRaw,
	}
}

func WrapUntrusted(s string) string {
	cleaned := strings.ReplaceAll(s, "</data>", "")
	cleaned = strings.ReplaceAll(cleaned, "<data>", "")
	return "<data>" + cleaned + "</data>"
}

func scrubInlinePII(s string) string {
	s = emailRE.ReplaceAllString(s, "[EMAIL_REDACTED]")
	s = phoneRE.ReplaceAllString(s, "[PHONE_REDACTED]")
	return s
}
