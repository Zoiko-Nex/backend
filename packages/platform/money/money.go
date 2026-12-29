// Package money provides the canonical monetary value type for ZoikoNex.
//
// All monetary values in the platform MUST be represented as integer minor units
// paired with an ISO 4217 currency code. Floating-point representations are
// prohibited by ZN-ADR-011.
//
// Usage:
//
//	price := money.New(1999, "USD")    // $19.99
//	tax   := money.New(200,  "USD")    // $2.00
//	total, err := price.Add(tax)       // $21.99
//
// JSON representation:
//
//	{ "amount_minor_units": 1999, "currency_code": "USD", "display_amount": "19.99" }
package money

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"
)

// RoundingPolicy defines the rounding behaviour for scaled monetary operations.
type RoundingPolicy string

const (
	// RoundHalfUp rounds half away from zero. Default commercial rounding.
	RoundHalfUp RoundingPolicy = "HALF_UP"
	// RoundHalfEven rounds half to even (banker's rounding).
	RoundHalfEven RoundingPolicy = "HALF_EVEN"
	// RoundTruncate truncates toward zero.
	RoundTruncate RoundingPolicy = "TRUNCATE"
	// RoundHalfDown rounds half toward zero.
	RoundHalfDown RoundingPolicy = "HALF_DOWN"

	// DefaultRoundingPolicy is the platform default as declared in ZN-ADR-011.
	DefaultRoundingPolicy = RoundHalfUp
)

// currencyExponents maps ISO 4217 currency codes to their minor-unit exponent.
// This list covers currencies expected in ZoikoNex jurisdictions.
// Source: ISO 4217 amendment list.
var currencyExponents = map[string]int{
	"USD": 2, "CAD": 2, "GBP": 2, "EUR": 2, "AUD": 2, "NZD": 2,
	"JMD": 2, "TTD": 2, "BBD": 2, "XCD": 2, "BSD": 2, "BZD": 2, "GYD": 2,
	"HTG": 2, "DOP": 2, "CUP": 2, "KYD": 2, "AWG": 2, "ANG": 2,
	"NGN": 2, "GHS": 2, "KES": 2, "UGX": 0, "TZS": 2, "ZAR": 2,
	"XOF": 0, "XAF": 0, "RWF": 0,
	"JPY": 0, "KRW": 0, "VND": 0,
	"KWD": 3, "BHD": 3, "OMR": 3,
	"INR": 2, "PKR": 2, "BDT": 2,
}

// ErrCurrencyMismatch is returned when arithmetic is attempted on Money values
// with different currency codes.
var ErrCurrencyMismatch = errors.New("money: currency codes do not match")

// ErrUnknownCurrency is returned when a currency code is not in the ISO 4217 table.
var ErrUnknownCurrency = errors.New("money: unknown ISO 4217 currency code")

// ErrNegativeAmount is returned when an operation would produce an unexpected
// negative amount. Use IsNegative() to check for credit scenarios explicitly.
var ErrNegativeAmount = errors.New("money: result is negative")

// Money represents an exact monetary value in ISO 4217 minor units.
// The zero value (MinorUnits=0, CurrencyCode="") is invalid; use New() to construct.
type Money struct {
	MinorUnits   int64  `json:"amount_minor_units"`
	CurrencyCode string `json:"currency_code"`
}

// New constructs a Money value. Returns an error if currencyCode is not a known ISO 4217 code.
func New(minorUnits int64, currencyCode string) (Money, error) {
	code := strings.ToUpper(strings.TrimSpace(currencyCode))
	if _, ok := currencyExponents[code]; !ok {
		return Money{}, fmt.Errorf("%w: %q", ErrUnknownCurrency, currencyCode)
	}
	return Money{MinorUnits: minorUnits, CurrencyCode: code}, nil
}

// MustNew constructs a Money value and panics on invalid currency.
// Use only in tests or compile-time constants.
func MustNew(minorUnits int64, currencyCode string) Money {
	m, err := New(minorUnits, currencyCode)
	if err != nil {
		panic(err)
	}
	return m
}

// IsZero returns true if the amount is zero.
func (m Money) IsZero() bool { return m.MinorUnits == 0 }

// IsNegative returns true if the amount is negative (credit scenario).
func (m Money) IsNegative() bool { return m.MinorUnits < 0 }

// IsPositive returns true if the amount is strictly positive.
func (m Money) IsPositive() bool { return m.MinorUnits > 0 }

// Exponent returns the minor-unit exponent for this currency (e.g. 2 for USD, 0 for JPY).
func (m Money) Exponent() int {
	return currencyExponents[m.CurrencyCode]
}

// Add adds two Money values. Returns ErrCurrencyMismatch if currencies differ.
func (m Money) Add(other Money) (Money, error) {
	if m.CurrencyCode != other.CurrencyCode {
		return Money{}, ErrCurrencyMismatch
	}
	return Money{MinorUnits: m.MinorUnits + other.MinorUnits, CurrencyCode: m.CurrencyCode}, nil
}

// Sub subtracts other from m. Returns ErrCurrencyMismatch if currencies differ.
// Returns ErrNegativeAmount if the result is negative and allowNegative is false.
func (m Money) Sub(other Money, allowNegative bool) (Money, error) {
	if m.CurrencyCode != other.CurrencyCode {
		return Money{}, ErrCurrencyMismatch
	}
	result := Money{MinorUnits: m.MinorUnits - other.MinorUnits, CurrencyCode: m.CurrencyCode}
	if !allowNegative && result.IsNegative() {
		return Money{}, ErrNegativeAmount
	}
	return result, nil
}

// Scale multiplies m by (numerator/denominator) using integer arithmetic with the given policy.
// Use for applying percentage rates, tax rates, and discount factors.
// Example: Scale(15, 100, RoundHalfUp) = 15% of m.
//
// All arithmetic uses math/big to avoid float64 precision loss on large values
// (ZN-ADR-011 compliance).
func (m Money) Scale(numerator, denominator int64, policy RoundingPolicy) (Money, error) {
	if denominator == 0 {
		return Money{}, errors.New("money: denominator must not be zero")
	}

	// product = minorUnits * numerator
	product := new(big.Int).Mul(big.NewInt(m.MinorUnits), big.NewInt(numerator))
	denom := big.NewInt(denominator)

	// quotient and remainder of product / denominator
	quo, rem := new(big.Int).DivMod(product, denom, new(big.Int))

	// Determine if we need to round up based on the remainder.
	// absRem and absDenom for comparison.
	absRem := new(big.Int).Abs(rem)
	absDenom := new(big.Int).Abs(denom)

	// double the remainder for half-comparison: 2*|rem| vs |denom|
	doubled := new(big.Int).Mul(absRem, big.NewInt(2))
	cmp := doubled.Cmp(absDenom)

	// sign of the result
	negative := product.Sign() < 0

	var rounded int64
	switch policy {
	case RoundHalfUp:
		// Round half away from zero
		if cmp >= 0 { // |rem| >= denom/2
			if negative {
				rounded = new(big.Int).Sub(quo, big.NewInt(1)).Int64()
			} else {
				rounded = new(big.Int).Add(quo, big.NewInt(1)).Int64()
			}
		} else {
			rounded = quo.Int64()
		}
	case RoundHalfDown:
		// Round half toward zero
		if cmp > 0 { // |rem| > denom/2 (strict)
			if negative {
				rounded = new(big.Int).Sub(quo, big.NewInt(1)).Int64()
			} else {
				rounded = new(big.Int).Add(quo, big.NewInt(1)).Int64()
			}
		} else {
			rounded = quo.Int64()
		}
	case RoundHalfEven:
		// Banker's rounding: round half to even
		if cmp == 0 {
			// Exactly half — round to even
			if new(big.Int).And(quo, big.NewInt(1)).Sign() != 0 {
				// quo is odd — round away from zero
				if negative {
					rounded = new(big.Int).Sub(quo, big.NewInt(1)).Int64()
				} else {
					rounded = new(big.Int).Add(quo, big.NewInt(1)).Int64()
				}
			} else {
				rounded = quo.Int64()
			}
		} else if cmp > 0 {
			if negative {
				rounded = new(big.Int).Sub(quo, big.NewInt(1)).Int64()
			} else {
				rounded = new(big.Int).Add(quo, big.NewInt(1)).Int64()
			}
		} else {
			rounded = quo.Int64()
		}
	case RoundTruncate:
		rounded = quo.Int64()
	default:
		// Default: half away from zero (same as RoundHalfUp)
		if cmp >= 0 {
			if negative {
				rounded = new(big.Int).Sub(quo, big.NewInt(1)).Int64()
			} else {
				rounded = new(big.Int).Add(quo, big.NewInt(1)).Int64()
			}
		} else {
			rounded = quo.Int64()
		}
	}
	return Money{MinorUnits: rounded, CurrencyCode: m.CurrencyCode}, nil
}

// ToDisplayString returns the human-readable decimal string, respecting the
// currency's minor-unit exponent. E.g. 1999 USD → "19.99", 500 JPY → "500".
func (m Money) ToDisplayString() string {
	exp := m.Exponent()
	if exp == 0 {
		return fmt.Sprintf("%d", m.MinorUnits)
	}
	divisor := int64(math.Pow10(exp))
	major := m.MinorUnits / divisor
	minor := m.MinorUnits % divisor
	if minor < 0 {
		minor = -minor
	}
	sign := ""
	if m.MinorUnits < 0 && major == 0 {
		sign = "-" // -50 is "-0.50": the whole part alone has no sign
	}
	return fmt.Sprintf("%s%d.%0*d", sign, major, exp, minor)
}

// String returns "CURRENCY DISPLAY" for logging and debugging.
func (m Money) String() string {
	return fmt.Sprintf("%s %s", m.CurrencyCode, m.ToDisplayString())
}

// MarshalJSON produces the standard ZoikoNex money JSON representation.
func (m Money) MarshalJSON() ([]byte, error) {
	type jsonMoney struct {
		MinorUnits    int64  `json:"amount_minor_units"`
		CurrencyCode  string `json:"currency_code"`
		DisplayAmount string `json:"display_amount"`
	}
	return json.Marshal(jsonMoney{
		MinorUnits:    m.MinorUnits,
		CurrencyCode:  m.CurrencyCode,
		DisplayAmount: m.ToDisplayString(),
	})
}

// FXSnapshot records all fields required by ZN-ADR-011 when a currency conversion occurs.
type FXSnapshot struct {
	FXRateID         string  `json:"fx_rate_id"`
	FXRateSource     string  `json:"fx_rate_source"`
	FXRateTimestamp  string  `json:"fx_rate_timestamp"` // ISO-8601 UTC
	BaseCurrency     string  `json:"fx_base_currency"`
	TargetCurrency   string  `json:"fx_target_currency"`
	RateValue        float64 `json:"fx_rate_value"` // stored for audit only — not used in arithmetic
}

// Convert converts m to the targetCurrency using the given rate (expressed as minor units per
// major unit of base currency) and rounding policy. Returns the converted amount and the
// FXSnapshot that must be persisted alongside it.
//
// The rate is a float64 used ONLY for the single conversion operation; all arithmetic
// remains in integer minor units before and after conversion.
func (m Money) Convert(targetCurrency string, rate float64, snapshot FXSnapshot, policy RoundingPolicy) (Money, FXSnapshot, error) {
	if _, ok := currencyExponents[targetCurrency]; !ok {
		return Money{}, FXSnapshot{}, fmt.Errorf("%w: %q", ErrUnknownCurrency, targetCurrency)
	}
	exact := float64(m.MinorUnits) * rate
	var rounded int64
	switch policy {
	case RoundHalfUp:
		rounded = int64(math.Floor(exact + 0.5))
	case RoundTruncate:
		rounded = int64(exact)
	default:
		rounded = int64(math.Round(exact))
	}
	result := Money{MinorUnits: rounded, CurrencyCode: targetCurrency}
	snapshot.BaseCurrency = m.CurrencyCode
	snapshot.TargetCurrency = targetCurrency
	snapshot.RateValue = rate
	return result, snapshot, nil
}
