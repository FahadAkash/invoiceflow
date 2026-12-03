package domain

import (
	"encoding/json"
	"testing"

	"github.com/shopspring/decimal"
	"pgregory.net/rapid"
)

func TestMoneyExactArithmetic(t *testing.T) {
	// Classic binary float failure 0.1 + 0.2 != 0.3 is exact in decimal.
	a := MustMoney("0.10")
	b := MustMoney("0.20")
	c := MustMoney("0.30")
	if !a.Add(b).Equal(c) {
		t.Fatalf("expected 0.10 + 0.20 == 0.30, got %s", a.Add(b))
	}

	qty := MustMoney("3")
	price := MustMoney("33.33")
	taxRate := MustMoney("0.06")
	net := qty.Mul(price)
	tax := net.Mul(taxRate).RoundHalfUp(2)
	gross := net.Add(tax)
	if gross.String() != "105.99" {
		t.Fatalf("expected 105.99, got %s", gross.String())
	}
}

func TestMoneyJSONStringRoundTrip(t *testing.T) {
	m := MustMoney("1060.50")
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `"1060.50"` {
		t.Fatalf("expected JSON string, got %s", string(b))
	}
	var out Money
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if !out.Equal(m) {
		t.Fatalf("roundtrip mismatch: %s != %s", out, m)
	}
}

func TestMoneyProperties(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		aCents := rapid.Int64Range(-100_000_000, 100_000_000).Draw(t, "aCents")
		bCents := rapid.Int64Range(-100_000_000, 100_000_000).Draw(t, "bCents")
		a := FromDecimal(decimal.New(aCents, -2))
		b := FromDecimal(decimal.New(bCents, -2))

		// Commutativity and additive inverse
		if !a.Add(b).Equal(b.Add(a)) {
			t.Fatalf("addition not commutative: %s + %s", a, b)
		}
		if !a.Add(b).Sub(b).Equal(a) {
			t.Fatalf("add/sub inverse failed: %s, %s", a, b)
		}
		// JSON round-trip preserves exact value
		encoded, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		var decoded Money
		if err := json.Unmarshal(encoded, &decoded); err != nil {
			t.Fatal(err)
		}
		if !decoded.Equal(a) {
			t.Fatalf("JSON round-trip altered value: %s != %s", decoded, a)
		}
	})
}
