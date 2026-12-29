package product

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrInvalidAllowance = errors.New("invalid allowance")
	// ErrAllowancesFixed: customers bought the plan with these allowances.
	ErrAllowancesFixed = errors.New("what a plan includes cannot change once it is on sale: make a new plan")
)

// Services a plan can include.
const (
	ServiceData    = "DATA"
	ServiceHotspot = "HOTSPOT"
	ServiceCalls   = "CALLS"
	ServiceTexts   = "TEXTS"
)

// allowanceUnits are the units each service is counted in.
var allowanceUnits = map[string][]string{
	ServiceData: {"GB", "MB"}, ServiceHotspot: {"GB", "MB"}, ServiceCalls: {"MINUTES"}, ServiceTexts: {"MESSAGES"},
}

// Allowance is how much of one service a plan includes per period.
type Allowance struct {
	Service   string `json:"service"`
	Unlimited bool   `json:"unlimited"`
	Amount    int64  `json:"amount,omitempty"`
	Unit      string `json:"unit,omitempty"`
	// AfterLimit is what happens to data after the amount: SLOWED or STOPS.
	AfterLimit string `json:"after_limit,omitempty"`
}

func (a Allowance) check() error {
	units, ok := allowanceUnits[a.Service]
	if !ok {
		return fmt.Errorf("%w: service must be DATA, HOTSPOT, CALLS or TEXTS", ErrInvalidAllowance)
	}
	if a.Unlimited {
		if a.Amount != 0 || a.Unit != "" || a.AfterLimit != "" {
			return fmt.Errorf("%w: unlimited %s has no amount", ErrInvalidAllowance, a.Service)
		}
		return nil
	}
	known := false
	for _, u := range units {
		known = known || a.Unit == u
	}
	if a.Amount <= 0 || !known {
		return fmt.Errorf("%w: %s needs an amount above 0 in %s", ErrInvalidAllowance, a.Service, strings.Join(units, " or "))
	}
	isData := a.Service == ServiceData || a.Service == ServiceHotspot
	if isData && a.AfterLimit != "SLOWED" && a.AfterLimit != "STOPS" {
		return fmt.Errorf("%w: say if %s is SLOWED or STOPS after the amount", ErrInvalidAllowance, a.Service)
	}
	if !isData && a.AfterLimit != "" {
		return fmt.Errorf("%w: after_limit is for data only", ErrInvalidAllowance)
	}
	return nil
}

// SetAllowances replaces what the plan includes; had are those recorded before.
// A plan on sale takes them once, when it has none. A commercial approval given
// before is withdrawn: it was for other contents.
func (p *Product) SetAllowances(had, list []Allowance, actor string) (*ProductEvent, error) {
	if strings.TrimSpace(actor) == "" {
		return nil, ErrMissingActor
	}
	if p.Status == StatusRetired || (p.Status != StatusDraft && p.Status != StatusReview && len(had) > 0) {
		return nil, ErrAllowancesFixed
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("%w: at least one service", ErrInvalidAllowance)
	}
	seen := map[string]bool{}
	for _, a := range list {
		if err := a.check(); err != nil {
			return nil, err
		}
		if seen[a.Service] {
			return nil, fmt.Errorf("%w: %s is there twice", ErrInvalidAllowance, a.Service)
		}
		seen[a.Service] = true
	}
	p.Mapping.CommercialApprovalRef, p.Mapping.CommercialApprovedAt, p.Mapping.CommercialApprovedBy = "", nil, ""
	p.Mapping.StoredSellable = nil
	e := p.mappingEvent("ProductAllowancesRecorded")
	e.Allowances = list
	return e, nil
}

// AllowanceRecord is what a plan includes, by whom and when it was recorded.
type AllowanceRecord struct {
	Allowances []Allowance `json:"allowances"`
	RecordedBy string      `json:"recorded_by,omitempty"`
	RecordedAt *time.Time  `json:"recorded_at,omitempty"`
}

// AllowanceRepository keeps what plans include.
type AllowanceRepository interface {
	Allowances(ctx context.Context, tenantID, productID string) (AllowanceRecord, error)
	ReplaceAllowances(ctx context.Context, p *Product, list []Allowance, actor string) error
}
