package rules

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"invoiceflow/internal/domain"
	"invoiceflow/internal/store"
)

type Rule struct {
	Code          string   `json:"code"`
	Type          string   `json:"type"`
	Field         string   `json:"field"`
	Of            string   `json:"of,omitempty"`
	Pattern       string   `json:"pattern,omitempty"`
	Allowed       []string `json:"allowed,omitempty"`
	Tolerance     string   `json:"tolerance,omitempty"`
	Table         string   `json:"table,omitempty"`
	Key           string   `json:"key,omitempty"`
	Column        string   `json:"column,omitempty"`
	MaxPastDays   int      `json:"maxPastDays,omitempty"`
	MaxFutureDays int      `json:"maxFutureDays,omitempty"`
	Severity      string   `json:"severity"`
}

type Definition struct {
	Version string `json:"version"`
	Rules   []Rule `json:"rules"`
}

type Fixture struct {
	RuleCode string                  `json:"ruleCode"`
	Invoice  domain.CanonicalInvoice `json:"invoice"`
	ShouldPass bool                  `json:"shouldPass"`
}

type LookupProvider interface {
	GetCustomerByExternalID(ctx context.Context, entityID, externalID string) (*store.Customer, error)
	InvoiceNumberExists(ctx context.Context, entityID string, docType domain.DocumentType, number, excludeInvoiceID string) (bool, error)
}

type Engine struct {
	Now func() time.Time
}

func NewEngine() *Engine {
	return &Engine{Now: func() time.Time { return time.Now().UTC() }}
}

// Evaluate runs EVERY rule in the rule set without short-circuiting (Section 10.5.3).
func (e *Engine) Evaluate(ctx context.Context, def Definition, entityID, invoiceID string, inv domain.CanonicalInvoice, lookup LookupProvider) []domain.ValidationError {
	var errs []domain.ValidationError
	for _, r := range def.Rules {
		if r.Severity == "" {
			r.Severity = "ERROR"
		}
		errs = append(errs, e.evalRule(ctx, def.Version, r, entityID, invoiceID, inv, lookup)...)
	}
	return errs
}

func (e *Engine) evalRule(ctx context.Context, ver string, r Rule, entityID, invoiceID string, inv domain.CanonicalInvoice, lookup LookupProvider) []domain.ValidationError {
	mkErr := func(field, expected, actual, msg string) domain.ValidationError {
		return domain.ValidationError{
			InvoiceID:      invoiceID,
			Stage:          "VALIDATE",
			RuleSetVersion: ver,
			RuleCode:       r.Code,
			Severity:       r.Severity,
			FieldPath:      field,
			Expected:       expected,
			Actual:         actual,
			Message:        msg,
		}
	}

	switch r.Type {
	case "required":
		val := getCanonicalField(inv, r.Field)
		if strings.TrimSpace(val) == "" {
			return []domain.ValidationError{mkErr(r.Field, "non-empty", "", fmt.Sprintf("missing required field %s", r.Field))}
		}
	case "regex":
		val := getCanonicalField(inv, r.Field)
		if strings.TrimSpace(val) == "" {
			return nil // required rule catches emptiness cleanly without duplicate noise
		}
		re, err := regexp.Compile(r.Pattern)
		if err != nil || !re.MatchString(val) {
			return []domain.ValidationError{mkErr(r.Field, r.Pattern, val, fmt.Sprintf("field %s failed format rule", r.Field))}
		}
	case "enum":
		if strings.HasPrefix(r.Field, "lines[].") {
			sub := strings.TrimPrefix(r.Field, "lines[].")
			var out []domain.ValidationError
			for idx, ln := range inv.Lines {
				val := getLineField(ln, sub)
				if !inSlice(val, r.Allowed) {
					out = append(out, mkErr(fmt.Sprintf("lines[%d].%s", idx, sub), strings.Join(r.Allowed, ","), val, fmt.Sprintf("value %q not in allowed list", val)))
				}
			}
			return out
		}
		val := getCanonicalField(inv, r.Field)
		if !inSlice(val, r.Allowed) {
			return []domain.ValidationError{mkErr(r.Field, strings.Join(r.Allowed, ","), val, fmt.Sprintf("value %q not in allowed list", val))}
		}
	case "line_math":
		tol := parseTolerance(r.Tolerance)
		var out []domain.ValidationError
		for idx, ln := range inv.Lines {
			qty, e1 := domain.ParseMoney(ln.Quantity)
			price, e2 := domain.ParseMoney(ln.UnitPrice)
			tax, e3 := domain.ParseMoney(ln.TaxAmount)
			tot, e4 := domain.ParseMoney(ln.LineTotal)
			if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
				out = append(out, mkErr(fmt.Sprintf("lines[%d].lineTotal", idx), "valid decimal", ln.LineTotal, "invalid line decimal value"))
				continue
			}
			expected := qty.Mul(price).RoundHalfUp(2).Add(tax)
			if !tot.WithinTolerance(expected, tol) {
				out = append(out, mkErr(fmt.Sprintf("lines[%d].lineTotal", idx), expected.String(), tot.String(), "line total mismatch"))
			}
		}
		return out
	case "sum_equals":
		tol := parseTolerance(r.Tolerance)
		target, err := domain.ParseMoney(getCanonicalField(inv, r.Field))
		if err != nil {
			return []domain.ValidationError{mkErr(r.Field, "valid decimal", getCanonicalField(inv, r.Field), "invalid sum target")}
		}
		sum := domain.Zero
		sub := strings.TrimPrefix(r.Of, "lines[].")
		for _, ln := range inv.Lines {
			part, err := domain.ParseMoney(getLineField(ln, sub))
			if err == nil {
				sum = sum.Add(part)
			}
		}
		if !target.WithinTolerance(sum, tol) {
			return []domain.ValidationError{mkErr(r.Field, sum.String(), target.String(), fmt.Sprintf("%s does not equal sum of %s", r.Field, r.Of))}
		}
	case "gross_equals":
		tol := parseTolerance(r.Tolerance)
		net, e1 := domain.ParseMoney(inv.Totals.Net)
		tax, e2 := domain.ParseMoney(inv.Totals.Tax)
		gross, e3 := domain.ParseMoney(inv.Totals.Gross)
		if e1 != nil || e2 != nil || e3 != nil {
			return []domain.ValidationError{mkErr("totals.gross", "valid decimal", inv.Totals.Gross, "invalid totals decimal")}
		}
		expected := net.Add(tax)
		if !gross.WithinTolerance(expected, tol) {
			return []domain.ValidationError{mkErr("totals.gross", expected.String(), gross.String(), "net + tax does not equal gross")}
		}
	case "date_window":
		val := getCanonicalField(inv, r.Field)
		parsed, err := time.Parse("2006-01-02", strings.TrimSpace(val))
		if err != nil {
			return []domain.ValidationError{mkErr(r.Field, "YYYY-MM-DD", val, "issueDate is missing or malformed")}
		}
		// Malaysia is UTC+8; compare against local MYT calendar day (Risk R12).
		myt := time.FixedZone("MYT", 8*3600)
		nowMYT := e.Now().In(myt)
		today := time.Date(nowMYT.Year(), nowMYT.Month(), nowMYT.Day(), 0, 0, 0, 0, time.UTC)
		minDate := today.AddDate(0, 0, -r.MaxPastDays)
		maxDate := today.AddDate(0, 0, r.MaxFutureDays)
		if parsed.Before(minDate) || parsed.After(maxDate) {
			return []domain.ValidationError{mkErr(r.Field, fmt.Sprintf("%s..%s", minDate.Format("2006-01-02"), maxDate.Format("2006-01-02")), val, "issueDate outside submission window")}
		}
	case "lookup_match":
		if lookup == nil || strings.TrimSpace(inv.Customer.TIN) == "" || strings.TrimSpace(inv.Customer.ExternalID) == "" {
			return nil
		}
		cust, err := lookup.GetCustomerByExternalID(ctx, entityID, inv.Customer.ExternalID)
		if err != nil || cust == nil || cust.TIN == "" {
			return nil
		}
		if !strings.EqualFold(strings.TrimSpace(inv.Customer.TIN), strings.TrimSpace(cust.TIN)) {
			return []domain.ValidationError{mkErr(r.Field, cust.TIN, inv.Customer.TIN, "customer TIN does not match customer master record")}
		}
	case "unique":
		if lookup == nil || strings.TrimSpace(inv.InvoiceNumber) == "" {
			return nil
		}
		exists, err := lookup.InvoiceNumberExists(ctx, entityID, inv.DocumentType, inv.InvoiceNumber, invoiceID)
		if err == nil && exists {
			return []domain.ValidationError{mkErr(r.Field, "unique invoiceNumber", inv.InvoiceNumber, "duplicate active invoice number")}
		}
	}
	return nil
}

// ValidateActivationFixtures enforces Section 10.5.3: every rule MUST have a passing and failing fixture that behave as expected.
func (e *Engine) ValidateActivationFixtures(ctx context.Context, def Definition, entityID string, fixtures []Fixture, lookup LookupProvider) error {
	if len(def.Rules) == 0 {
		return fmt.Errorf("rule set %s has no rules", def.Version)
	}
	passSeen := make(map[string]bool)
	failSeen := make(map[string]bool)

	for _, fx := range fixtures {
		errs := e.Evaluate(ctx, def, entityID, "fixture-inv", fx.Invoice, lookup)
		hasRuleCode := false
		for _, er := range errs {
			if er.RuleCode == fx.RuleCode {
				hasRuleCode = true
				break
			}
		}
		if fx.ShouldPass {
			if hasRuleCode {
				return fmt.Errorf("passing fixture for rule %s unexpectedly triggered %s", fx.RuleCode, fx.RuleCode)
			}
			passSeen[fx.RuleCode] = true
		} else {
			if !hasRuleCode {
				return fmt.Errorf("failing fixture for rule %s did not trigger %s", fx.RuleCode, fx.RuleCode)
			}
			failSeen[fx.RuleCode] = true
		}
	}
	for _, r := range def.Rules {
		if !passSeen[r.Code] || !failSeen[r.Code] {
			return fmt.Errorf("rule %s missing required passing (%v) or failing (%v) golden fixture", r.Code, passSeen[r.Code], failSeen[r.Code])
		}
	}
	return nil
}

func ParseDefinition(raw json.RawMessage) (Definition, error) {
	var d Definition
	err := json.Unmarshal(raw, &d)
	return d, err
}

// ApplyPatch applies a dot-path field correction on a canonical invoice for dry-run or operator correction.
func ApplyPatch(inv domain.CanonicalInvoice, fieldPath, newValue string) (domain.CanonicalInvoice, error) {
	switch fieldPath {
	case "invoiceNumber":
		inv.InvoiceNumber = newValue
	case "issueDate":
		inv.IssueDate = newValue
	case "currency":
		inv.Currency = newValue
	case "customer.tin":
		inv.Customer.TIN = newValue
	case "customer.externalId":
		inv.Customer.ExternalID = newValue
	case "customer.name":
		inv.Customer.Name = newValue
	case "totals.net":
		inv.Totals.Net = newValue
	case "totals.tax":
		inv.Totals.Tax = newValue
	case "totals.gross":
		inv.Totals.Gross = newValue
	default:
		return inv, fmt.Errorf("unsupported canonical patch field %q", fieldPath)
	}
	return inv, nil
}

func getCanonicalField(inv domain.CanonicalInvoice, path string) string {
	switch path {
	case "documentType":
		return string(inv.DocumentType)
	case "invoiceNumber":
		return inv.InvoiceNumber
	case "issueDate":
		return inv.IssueDate
	case "currency":
		return inv.Currency
	case "supplier.tin":
		return inv.Supplier.TIN
	case "customer.externalId":
		return inv.Customer.ExternalID
	case "customer.tin":
		return inv.Customer.TIN
	case "customer.name":
		return inv.Customer.Name
	case "totals.net":
		return inv.Totals.Net
	case "totals.tax":
		return inv.Totals.Tax
	case "totals.gross":
		return inv.Totals.Gross
	default:
		return ""
	}
}

func getLineField(ln domain.LineItem, sub string) string {
	switch sub {
	case "description":
		return ln.Description
	case "quantity":
		return ln.Quantity
	case "unitPrice":
		return ln.UnitPrice
	case "taxCategory":
		return ln.TaxCategory
	case "taxRate":
		return ln.TaxRate
	case "taxAmount":
		return ln.TaxAmount
	case "lineTotal":
		return ln.LineTotal
	default:
		return ""
	}
}

func parseTolerance(s string) domain.Money {
	if s == "" {
		return domain.Zero
	}
	m, err := domain.ParseMoney(s)
	if err != nil {
		return domain.Zero
	}
	return m
}

func inSlice(val string, list []string) bool {
	for _, x := range list {
		if x == val {
			return true
		}
	}
	return false
}
