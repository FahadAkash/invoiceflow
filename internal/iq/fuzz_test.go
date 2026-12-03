package iq

import "testing"

func FuzzVerifyAndParseOutput(f *testing.F) {
	f.Add(`{"summary":"ok","rootCauses":[],"suggestedActions":[],"needsHuman":true,"unknowns":[]}`)
	f.Add(`{"summary":"compliant invoice","rootCauses":[{"ruleCode":"X","evidence":[]}],"needsHuman":false}`)
	f.Fuzz(func(t *testing.T, raw string) {
		out, err := ParseOutput(raw)
		if err != nil {
			return
		}
		_ = Verify(out, ContextPackage{
			RuleCodes: map[string]bool{"TIN_MISSING": true},
			Facts:     map[string]string{"canonical:customer.tin": ""},
		})
	})
}
