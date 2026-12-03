package transform

import (
	"testing"
)

func TestDefaultMapperTable(t *testing.T) {
	mapper, err := NewDefaultMapper()
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name        string
		raw         string
		wantErrCode string
		wantGross   string
		wantDate    string
	}{
		{
			name:      "valid sap-v3 record",
			raw:       `{"billDocNo":"INV-2026-000123","custId":"C102","custTin":"IG0000000001","postingDate":"20261201","curr":"MYR","items":[{"text":"Postpaid plan","qty":1,"price":"1000.00","taxCode":"SST6"}]}`,
			wantGross: "1060.00",
			wantDate:  "2026-12-01",
		},
		{
			name:        "missing postingDate",
			raw:         `{"billDocNo":"INV-2026-000124","custId":"C102","items":[{"text":"Plan","qty":1,"price":"10.00","taxCode":"SST6"}]}`,
			wantErrCode: "MAPPING_FIELD_MISSING",
		},
		{
			name:        "invalid date format",
			raw:         `{"billDocNo":"INV-2026-000125","custId":"C102","postingDate":"NOTADATE","items":[{"text":"Plan","qty":1,"price":"10.00","taxCode":"SST6"}]}`,
			wantErrCode: "MAPPING_TYPE_INVALID",
		},
		{
			name:        "invalid decimal price",
			raw:         `{"billDocNo":"INV-2026-000126","custId":"C102","postingDate":"20261201","items":[{"text":"Plan","qty":1,"price":"abc","taxCode":"SST6"}]}`,
			wantErrCode: "MAPPING_TYPE_INVALID",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			canon, errs := mapper.Map([]byte(tc.raw), "C0000000001", "Demo Telco Sdn Bhd", "SAP", "TXN-1", "B-1", "INVOICE")
			if tc.wantErrCode != "" {
				if len(errs) == 0 || errs[0].RuleCode != tc.wantErrCode {
					t.Fatalf("expected error %s, got %+v", tc.wantErrCode, errs)
				}
				return
			}
			if len(errs) > 0 {
				t.Fatalf("unexpected errors: %+v", errs)
			}
			if canon.Totals.Gross != tc.wantGross || canon.IssueDate != tc.wantDate {
				t.Fatalf("got gross=%s date=%s, want gross=%s date=%s", canon.Totals.Gross, canon.IssueDate, tc.wantGross, tc.wantDate)
			}
		})
	}
}
