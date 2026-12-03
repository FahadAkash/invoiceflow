package domain

import (
	"encoding/json"
	"fmt"

	"github.com/shopspring/decimal"
)

// Money wraps shopspring/decimal to guarantee exact fixed-point arithmetic (never float64).
type Money struct {
	d decimal.Decimal
}

var Zero = Money{d: decimal.Zero}

// ParseMoney parses a decimal string (e.g., "1000.00") into Money.
func ParseMoney(s string) (Money, error) {
	d, err := decimal.NewFromString(s)
	if err != nil {
		return Money{}, fmt.Errorf("invalid money value %q: %w", s, err)
	}
	return Money{d: d}, nil
}

// MustMoney parses a constant decimal literal for fixtures/tests.
func MustMoney(s string) Money {
	m, err := ParseMoney(s)
	if err != nil {
		panic(err)
	}
	return m
}

// FromDecimal constructs Money from a decimal.Decimal.
func FromDecimal(d decimal.Decimal) Money {
	return Money{d: d}
}

func (m Money) Decimal() decimal.Decimal { return m.d }
func (m Money) Add(o Money) Money        { return Money{d: m.d.Add(o.d)} }
func (m Money) Sub(o Money) Money        { return Money{d: m.d.Sub(o.d)} }
func (m Money) Mul(o Money) Money        { return Money{d: m.d.Mul(o.d)} }
func (m Money) Div(o Money) Money        { return Money{d: m.d.Div(o.d)} }
func (m Money) Abs() Money               { return Money{d: m.d.Abs()} }
func (m Money) Equal(o Money) bool       { return m.d.Equal(o.d) }
func (m Money) LessThanOrEqual(o Money) bool {
	return m.d.LessThanOrEqual(o.d)
}

// RoundHalfUp rounds to the configured decimal places (2 for MYR sen).
func (m Money) RoundHalfUp(places int32) Money {
	return Money{d: m.d.Round(places)}
}

// WithinTolerance returns true when |m - target| <= tolerance.
func (m Money) WithinTolerance(target, tolerance Money) bool {
	return m.Sub(target).Abs().LessThanOrEqual(tolerance)
}

func (m Money) String() string {
	return m.d.StringFixed(2)
}

// MarshalJSON encodes Money strictly as a JSON string to preserve precision.
func (m Money) MarshalJSON() ([]byte, error) {
	return json.Marshal(m.String())
}

// UnmarshalJSON accepts either a JSON decimal string or JSON number cleanly into decimal.
func (m *Money) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		parsed, err := ParseMoney(s)
		if err != nil {
			return err
		}
		*m = parsed
		return nil
	}
	var d decimal.Decimal
	if err := json.Unmarshal(b, &d); err != nil {
		return err
	}
	m.d = d
	return nil
}
