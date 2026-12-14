package rating

import (
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/services/rating-charging/internal/repository/catalogue"
)

var (
	// ErrNoPriceRule: no USAGE_BASED rule of the product applies to this usage
	// (currency, jurisdiction and usage time).
	ErrNoPriceRule = errors.New("no usage-based price rule applies to this usage")
	// ErrUnitMismatch: the rule prices a different unit from the usage, or
	// states no unit at all.
	ErrUnitMismatch = errors.New("usage quantity_unit does not match the price rule's usage_unit")
	// ErrInvalidQuantity: quantity is not a non-negative decimal.
	ErrInvalidQuantity = errors.New("quantity must be a non-negative decimal number")
	// ErrMissingUsageTime: usage_occurred_at is missing. Prices are chosen by the
	// usage time, so without it every rule would look not yet in force.
	ErrMissingUsageTime = errors.New("usage_occurred_at is required")
	// ErrAmountOverflow: the computed charge does not fit in int64 minor units.
	ErrAmountOverflow = errors.New("computed charge is too large")
)

// selectPriceRule picks the USAGE_BASED rule in force at the usage time for
// the usage currency. A rule for the account's jurisdiction is preferred over
// one with no jurisdiction; rules for other jurisdictions never apply. Among
// equals the most recently effective rule wins.
func selectPriceRule(rules []catalogue.PriceRule, currency, jurisdiction string, at time.Time) (*catalogue.PriceRule, error) {
	var best *catalogue.PriceRule
	bestSpecific := false
	for i := range rules {
		r := &rules[i]
		if r.ChargeStructure != "USAGE_BASED" || !strings.EqualFold(r.CurrencyCode, currency) {
			continue
		}
		if r.EffectiveFrom.After(at) || (r.EffectiveTo != nil && !r.EffectiveTo.After(at)) {
			continue
		}
		specific := r.JurisdictionCode != ""
		if specific && !strings.EqualFold(r.JurisdictionCode, jurisdiction) {
			continue
		}
		if best == nil || (specific && !bestSpecific) ||
			(specific == bestSpecific && r.EffectiveFrom.After(best.EffectiveFrom)) {
			best, bestSpecific = r, specific
		}
	}
	if best == nil {
		return nil, ErrNoPriceRule
	}
	return best, nil
}

// computeCharge prices quantity of unit under rule: quantity / usage_unit_size
// x amount, rounded half up to whole minor units. Exact rational arithmetic;
// no floats.
func computeCharge(rule *catalogue.PriceRule, quantity, unit string) (int64, error) {
	if rule.UsageUnit == "" || !strings.EqualFold(rule.UsageUnit, unit) {
		return 0, fmt.Errorf("%w: usage is in %q, rule %s prices %q", ErrUnitMismatch, unit, rule.ID, rule.UsageUnit)
	}
	q, ok := new(big.Rat).SetString(strings.TrimSpace(quantity))
	if !ok || q.Sign() < 0 {
		return 0, ErrInvalidQuantity
	}
	size := rule.UsageUnitSize
	if size < 1 {
		size = 1
	}
	charge := new(big.Rat).Mul(q, new(big.Rat).SetInt64(rule.AmountMinorUnits))
	charge.Quo(charge, new(big.Rat).SetInt64(size))
	// half up: floor(charge + 1/2) for a non-negative charge
	charge.Add(charge, big.NewRat(1, 2))
	whole := new(big.Int).Quo(charge.Num(), charge.Denom())
	if !whole.IsInt64() {
		return 0, ErrAmountOverflow
	}
	return whole.Int64(), nil
}
