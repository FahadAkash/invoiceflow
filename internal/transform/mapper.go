package transform

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"invoiceflow/internal/domain"
	"invoiceflow/internal/rules"
)

//go:embed mappings/sap-v3.yaml
var defaultSAPMapping []byte

type TaxLookup struct {
	Category string `yaml:"category"`
	Rate     string `yaml:"rate"`
}

type FieldRule struct {
	Path    string `yaml:"path"`
	Parse   string `yaml:"parse"`
	Default string `yaml:"default"`
}

type MappingConfig struct {
	Version      string                          `yaml:"version"`
	DocumentType domain.DocumentType             `yaml:"documentType"`
	Lookups      map[string]map[string]TaxLookup `yaml:"lookups"`
	Fields       map[string]any                  `yaml:"fields"`
}

type Mapper struct {
	cfg MappingConfig
}

func NewDefaultMapper() (*Mapper, error) {
	return NewMapperFromYAML(defaultSAPMapping)
}

func NewMapperFromYAML(data []byte) (*Mapper, error) {
	var cfg MappingConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse mapping yaml: %w", err)
	}
	if cfg.Version == "" {
		cfg.Version = "sap-v3"
	}
	if cfg.DocumentType == "" {
		cfg.DocumentType = domain.DocTypeInvoice
	}
	return &Mapper{cfg: cfg}, nil
}

func (m *Mapper) Version() string { return m.cfg.Version }

// Map transforms a raw source JSON record into CanonicalInvoice deterministically.
// It returns structured TRANSFORM errors when required fields or types fail.
func (m *Mapper) Map(raw []byte, entityTIN, entityName, sourceSystem, txnID, batchRef string, docType domain.DocumentType) (domain.CanonicalInvoice, []domain.ValidationError) {
	var src map[string]any
	if err := json.Unmarshal(raw, &src); err != nil {
		return domain.CanonicalInvoice{}, []domain.ValidationError{{
			Stage:     "TRANSFORM",
			RuleCode:  rules.ErrMappingTypeInvalid,
			Severity:  "ERROR",
			FieldPath: "$",
			Message:   fmt.Sprintf("invalid JSON source record: %v", err),
		}}
	}

	var errs []domain.ValidationError
	if docType == "" {
		docType = m.cfg.DocumentType
	}

	invNum := strField(src, "billDocNo")
	if invNum == "" {
		errs = append(errs, domain.ValidationError{
			Stage: "TRANSFORM", RuleCode: rules.ErrMappingFieldMissing, Severity: "ERROR",
			FieldPath: "$.billDocNo", Message: "billDocNo is required",
		})
	}

	rawDate := strField(src, "postingDate")
	var issueDate string
	if rawDate == "" {
		errs = append(errs, domain.ValidationError{
			Stage: "TRANSFORM", RuleCode: rules.ErrMappingFieldMissing, Severity: "ERROR",
			FieldPath: "$.postingDate", Message: "postingDate is required",
		})
	} else {
		parsed, err := parseDate(rawDate)
		if err != nil {
			errs = append(errs, domain.ValidationError{
				Stage: "TRANSFORM", RuleCode: rules.ErrMappingTypeInvalid, Severity: "ERROR",
				FieldPath: "$.postingDate", Expected: "YYYYMMDD or YYYY-MM-DD", Actual: rawDate,
				Message: "invalid postingDate format",
			})
		} else {
			issueDate = parsed
		}
	}

	curr := strField(src, "curr")
	if curr == "" {
		curr = "MYR"
	}

	custID := strField(src, "custId")
	if custID == "" {
		errs = append(errs, domain.ValidationError{
			Stage: "TRANSFORM", RuleCode: rules.ErrMappingFieldMissing, Severity: "ERROR",
			FieldPath: "$.custId", Message: "custId is required",
		})
	}
	custTIN := strField(src, "custTin")
	custName := strField(src, "custName")

	rawItems, ok := src["items"].([]any)
	if !ok || len(rawItems) == 0 {
		errs = append(errs, domain.ValidationError{
			Stage: "TRANSFORM", RuleCode: rules.ErrMappingFieldMissing, Severity: "ERROR",
			FieldPath: "$.items", Message: "at least one line item is required",
		})
	}

	var lines []domain.LineItem
	netTotal := domain.Zero
	taxTotal := domain.Zero
	grossTotal := domain.Zero

	for idx, it := range rawItems {
		itemMap, ok := it.(map[string]any)
		if !ok {
			errs = append(errs, domain.ValidationError{
				Stage: "TRANSFORM", RuleCode: rules.ErrMappingTypeInvalid, Severity: "ERROR",
				FieldPath: fmt.Sprintf("$.items[%d]", idx), Message: "line item must be an object",
			})
			continue
		}
		desc := strField(itemMap, "text")
		qtyStr := numStringField(itemMap, "qty")
		priceStr := numStringField(itemMap, "price")
		taxCode := strField(itemMap, "taxCode")

		qty, errQ := domain.ParseMoney(qtyStr)
		if qtyStr == "" || errQ != nil {
			errs = append(errs, domain.ValidationError{
				Stage: "TRANSFORM", RuleCode: rules.ErrMappingTypeInvalid, Severity: "ERROR",
				FieldPath: fmt.Sprintf("$.items[%d].qty", idx), Actual: qtyStr, Message: "invalid quantity decimal",
			})
			continue
		}
		price, errP := domain.ParseMoney(priceStr)
		if priceStr == "" || errP != nil {
			errs = append(errs, domain.ValidationError{
				Stage: "TRANSFORM", RuleCode: rules.ErrMappingTypeInvalid, Severity: "ERROR",
				FieldPath: fmt.Sprintf("$.items[%d].price", idx), Actual: priceStr, Message: "invalid unit price decimal",
			})
			continue
		}

		taxCat := taxCode
		taxRateStr := "0.00"
		if lookup, exists := m.cfg.Lookups["tax-codes"][taxCode]; exists {
			taxCat = lookup.Category
			taxRateStr = lookup.Rate
		}
		if explicitRate := numStringField(itemMap, "taxRate"); explicitRate != "" {
			taxRateStr = explicitRate
		}
		taxRate, errR := domain.ParseMoney(taxRateStr)
		if errR != nil {
			taxRate = domain.Zero
		}

		lineNet := qty.Mul(price).RoundHalfUp(2)
		lineTax := lineNet.Mul(taxRate).Div(domain.MustMoney("100")).RoundHalfUp(2)
		if explicitTax := numStringField(itemMap, "taxAmount"); explicitTax != "" {
			if parsedTax, err := domain.ParseMoney(explicitTax); err == nil {
				lineTax = parsedTax
			}
		}
		lineTotal := lineNet.Add(lineTax)
		if explicitTotal := numStringField(itemMap, "lineTotal"); explicitTotal != "" {
			if parsedTotal, err := domain.ParseMoney(explicitTotal); err == nil {
				lineTotal = parsedTotal
			}
		}

		netTotal = netTotal.Add(lineNet)
		taxTotal = taxTotal.Add(lineTax)
		grossTotal = grossTotal.Add(lineTotal)

		lines = append(lines, domain.LineItem{
			LineNo:      idx + 1,
			Description: desc,
			Quantity:    qty.Decimal().String(),
			UnitPrice:   price.String(),
			TaxCategory: taxCat,
			TaxRate:     taxRate.String(),
			TaxAmount:   lineTax.String(),
			LineTotal:   lineTotal.String(),
		})
	}

	if len(errs) > 0 {
		return domain.CanonicalInvoice{}, errs
	}

	// Allow explicit totals override when testing arithmetic validation rules downstream.
	netStr, taxStr, grossStr := netTotal.String(), taxTotal.String(), grossTotal.String()
	if s := numStringField(src, "netTotal"); s != "" {
		netStr = s
	}
	if s := numStringField(src, "taxTotal"); s != "" {
		taxStr = s
	}
	if s := numStringField(src, "grossTotal"); s != "" {
		grossStr = s
	}

	return domain.CanonicalInvoice{
		DocumentType:  docType,
		InvoiceNumber: invNum,
		IssueDate:     issueDate,
		Currency:      curr,
		Supplier: domain.Party{
			TIN:  entityTIN,
			Name: entityName,
		},
		Customer: domain.Party{
			ExternalID: custID,
			TIN:        custTIN,
			Name:       custName,
		},
		Lines: lines,
		Totals: domain.Totals{
			Net:   netStr,
			Tax:   taxStr,
			Gross: grossStr,
		},
		Source: domain.SourceRef{
			System:   sourceSystem,
			TxnID:    txnID,
			BatchRef: batchRef,
		},
	}, nil
}

func parseDate(v string) (string, error) {
	for _, layout := range []string{"20060102", "2006-01-02"} {
		if t, err := time.Parse(layout, strings.TrimSpace(v)); err == nil {
			return t.Format("2006-01-02"), nil
		}
	}
	return "", fmt.Errorf("unsupported date %q", v)
}

func strField(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", t))
	}
}

func numStringField(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int:
		return strconv.Itoa(t)
	case json.Number:
		return t.String()
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", t))
	}
}
