package transform

import "testing"

func FuzzMapperMap(f *testing.F) {
	f.Add([]byte(`{"billDocNo":"INV-1","custId":"C1","postingDate":"20261201","items":[{"text":"A","qty":1,"price":"10.00","taxCode":"SST6"}]}`))
	f.Add([]byte(`{bad json`))
	m, _ := NewDefaultMapper()
	f.Fuzz(func(t *testing.T, raw []byte) {
		_, _ = m.Map(raw, "C1", "Supplier", "SAP", "T1", "B1", "INVOICE")
	})
}
