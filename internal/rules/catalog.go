package rules

// Error code catalog from Section 9.4 (all 19 codes).
const (
	ErrMappingFieldMissing    = "MAPPING_FIELD_MISSING"
	ErrMappingTypeInvalid     = "MAPPING_TYPE_INVALID"
	ErrMandatoryFieldMissing  = "MANDATORY_FIELD_MISSING"
	ErrTINMissing             = "TIN_MISSING"
	ErrTINFormatInvalid       = "TIN_FORMAT_INVALID"
	ErrTINCustomerMismatch    = "TIN_CUSTOMER_MISMATCH"
	ErrTaxRateUnknown         = "TAX_RATE_UNKNOWN"
	ErrLineTotalMismatch      = "LINE_TOTAL_MISMATCH"
	ErrTaxTotalMismatch       = "TAX_TOTAL_MISMATCH"
	ErrGrossTotalMismatch     = "GROSS_TOTAL_MISMATCH"
	ErrCurrencyUnsupported    = "CURRENCY_UNSUPPORTED"
	ErrDateInvalid            = "DATE_INVALID"
	ErrDateOutOfWindow        = "DATE_OUT_OF_WINDOW"
	ErrDuplicateInvoiceNumber = "DUPLICATE_INVOICE_NUMBER"
	ErrCodeListInvalid        = "CODE_LIST_INVALID"
	ErrLHDNSchemaError        = "LHDN_SCHEMA_ERROR"
	ErrLHDNTINRejected        = "LHDN_TIN_REJECTED"
	ErrLHDNDuplicate          = "LHDN_DUPLICATE"
	ErrLHDNUnknown            = "LHDN_UNKNOWN"
)

// CatalogDescriptions provides deterministic fallback human descriptions for every rule code.
var CatalogDescriptions = map[string]string{
	ErrMappingFieldMissing:    "A required source field was absent during transformation.",
	ErrMappingTypeInvalid:     "A source value could not be parsed into the expected date or decimal type.",
	ErrMandatoryFieldMissing:  "A mandatory canonical invoice field is empty.",
	ErrTINMissing:             "Customer Tax Identification Number (TIN) is required but absent.",
	ErrTINFormatInvalid:       "Customer TIN does not match the configured format pattern.",
	ErrTINCustomerMismatch:    "Invoice customer TIN differs from the customer master record.",
	ErrTaxRateUnknown:         "Tax category or rate is not present in the configured code list.",
	ErrLineTotalMismatch:      "Line quantity x unit price + line tax does not equal line total.",
	ErrTaxTotalMismatch:       "Sum of line tax amounts does not match totals.tax.",
	ErrGrossTotalMismatch:     "Net + tax does not equal totals.gross.",
	ErrCurrencyUnsupported:    "Currency code is not in the permitted currency list.",
	ErrDateInvalid:            "Issue date is missing or malformed.",
	ErrDateOutOfWindow:        "Issue date falls outside the allowed submission window.",
	ErrDuplicateInvoiceNumber: "Invoice number is already used by an active document of this type.",
	ErrCodeListInvalid:        "A coded field value is not valid in its reference code list.",
	ErrLHDNSchemaError:        "Tax authority validation reported a structural schema error.",
	ErrLHDNTINRejected:        "Tax authority rejected the supplier or customer TIN.",
	ErrLHDNDuplicate:          "Tax authority reported a duplicate document code number.",
	ErrLHDNUnknown:            "Tax authority returned an unrecognized error code (possible specification change).",
}

var KnownLHDNCodes = map[string]bool{
	ErrLHDNSchemaError: true,
	ErrLHDNTINRejected: true,
	ErrLHDNDuplicate:   true,
}

// ClassifyLHDNCode maps an upstream error code to our internal catalog or ErrLHDNUnknown (FR-33).
func ClassifyLHDNCode(code string) (mapped string, isUnknown bool) {
	if KnownLHDNCodes[code] {
		return code, false
	}
	return ErrLHDNUnknown, true
}
