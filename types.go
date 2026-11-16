package satsio

import (
	"encoding/json"
	"strings"

	"github.com/shopspring/decimal"
)

// Side is an order or trade side.
type Side string

const (
	Buy  Side = "BUY"
	Sell Side = "SELL"
)

// UnmarshalJSON upper-cases the side: some routes pass the stored value through as is.
func (s *Side) UnmarshalJSON(b []byte) error {
	var v string
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*s = Side(strings.ToUpper(v))
	return nil
}

// NullDecimal is a decimal the API may leave out: it sends "" (or null) when
// there is no value yet, e.g. the last price of a market that has not traded.
type NullDecimal decimal.NullDecimal

// UnmarshalJSON accepts a decimal string or number, "" and null.
func (n *NullDecimal) UnmarshalJSON(b []byte) error {
	if s := string(b); s == `""` || s == "null" {
		*n = NullDecimal{}
		return nil
	}
	var d decimal.Decimal
	if err := d.UnmarshalJSON(b); err != nil {
		return err
	}
	*n = NullDecimal{Decimal: d, Valid: true}
	return nil
}

// MarshalJSON writes the decimal as a string, or "" when there is no value.
func (n NullDecimal) MarshalJSON() ([]byte, error) {
	if !n.Valid {
		return []byte(`""`), nil
	}
	return n.Decimal.MarshalJSON()
}
