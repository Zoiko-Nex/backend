package costline

import (
	"errors"
	"strconv"
	"time"
)

// ─── Partner Cost Line Aggregate ────────────────────────────────────────────
// Domain 11: Partner Settlement — Class A (Financial Truth)
// Append-only. No hard delete. Corrections by reversal only (P1-1 / Appendix B).
//
// Every partner-cost charge carries cost lineage at rating time (Build Contract §8).
// Money uses integer minor_units + ISO 4217 currency_code (ZN-ADR-011).
//
// Settlement types cover: wholesale cost, revenue share, commission,
// carrier cost, ILD cost, device protection.

// ─── Domain Errors ──────────────────────────────────────────────────────────

var (
	ErrCostLineNotFound      = errors.New("partner cost line not found")
	ErrInvalidSettlementType = errors.New("invalid settlement type")
	ErrMissingTenantID       = errors.New("tenant ID is required")
	ErrMissingPartnerID      = errors.New("partner ID is required")
	ErrMissingCurrency       = errors.New("currency code is required")
	ErrInvalidAmount         = errors.New("cost amount must be non-negative")
	ErrInvalidSharePct       = errors.New("share percentage must be between 0 and 100")
	ErrReversalOfReversal    = errors.New("cannot reverse a reversal")
	ErrAlreadyReversed       = errors.New("cost line has already been reversed")
)

// ─── Settlement Type Constants ──────────────────────────────────────────────

const (
	SettlementTypeWholesaleCost    = "WHOLESALE_COST"
	SettlementTypeRevenueShare     = "REVENUE_SHARE"
	SettlementTypeCommission       = "COMMISSION"
	SettlementTypeCarrierCost      = "CARRIER_COST"
	SettlementTypeILDCost          = "ILD_COST"
	SettlementTypeDeviceProtection = "DEVICE_PROTECTION"
)

// ValidSettlementTypes is the set of allowed settlement type values.
var ValidSettlementTypes = map[string]bool{
	SettlementTypeWholesaleCost:    true,
	SettlementTypeRevenueShare:     true,
	SettlementTypeCommission:       true,
	SettlementTypeCarrierCost:      true,
	SettlementTypeILDCost:          true,
	SettlementTypeDeviceProtection: true,
}

// ─── Status Constants ───────────────────────────────────────────────────────

const (
	StatusActive   = "ACTIVE"
	StatusReversed = "REVERSED"
)

// ─── Domain Events ──────────────────────────────────────────────────────────

// CostLineEvent represents a domain event from cost line mutations.
type CostLineEvent struct {
	CostLineID           string    `json:"cost_line_id"`
	TenantID             string    `json:"tenant_id"`
	EventType            string    `json:"event_type"`
	PartnerID            string    `json:"partner_id"`
	SettlementType       string    `json:"settlement_type"`
	CostAmountMinorUnits int64     `json:"cost_amount_minor_units"`
	CurrencyCode         string    `json:"currency_code"`
	Timestamp            time.Time `json:"timestamp"`
	EvidenceID           string    `json:"evidence_id,omitempty"`
}

// ─── PartnerCostLine Struct ─────────────────────────────────────────────────

// PartnerCostLine represents a single partner cost charge recorded at rating time.
// Class A: append-only; corrections only by reversal.
type PartnerCostLine struct {
	ID                  string `json:"id"`
	TenantID            string `json:"tenant_id"`
	BrandID             string `json:"brand_id"`
	CountryCode         string `json:"country_code"`
	JurisdictionCode    string `json:"jurisdiction_code"`
	DataResidencyRegion string `json:"data_residency_region"`

	PartnerID   string `json:"partner_id"`
	PartnerName string `json:"partner_name"`

	// Source tracing — reference to rated charge that spawned this cost
	RatedChargeID string `json:"rated_charge_id,omitempty"`
	InvoiceID     string `json:"invoice_id,omitempty"`

	SettlementType string `json:"settlement_type"`
	Status         string `json:"status"` // ACTIVE or REVERSED

	// Financial amounts — exact money per ZN-ADR-011
	CostAmountMinorUnits    int64   `json:"cost_amount_minor_units"`
	RevenueAmountMinorUnits *int64  `json:"revenue_amount_minor_units,omitempty"`
	SharePercentage         *string `json:"share_percentage,omitempty"` // NUMERIC(7,4) as string
	CurrencyCode            string  `json:"currency_code"`
	RoundingPolicyID        string  `json:"rounding_policy_id"`

	// FX fields (when cross-currency applies — ADR-005)
	FxRateID        string     `json:"fx_rate_id,omitempty"`
	FxRateSource    string     `json:"fx_rate_source,omitempty"`
	FxRateTimestamp *time.Time `json:"fx_rate_timestamp,omitempty"`

	SettlementPeriod string `json:"settlement_period,omitempty"`

	// Reversal link — if this line is a reversal, points to original
	ReversedCostLineID string `json:"reversed_cost_line_id,omitempty"`
	ReversalReason     string `json:"reversal_reason,omitempty"`

	// Tracing (mandatory schema baseline — Appendix A)
	CorrelationID string `json:"correlation_id,omitempty"`
	CausationID   string `json:"causation_id,omitempty"`
	SourceSystem  string `json:"source_system,omitempty"`
	TraceID       string `json:"trace_id,omitempty"`
	EvidenceID    string `json:"evidence_id,omitempty"`

	// Class A extensions (Appendix A)
	LedgerEntryID        string `json:"ledger_entry_id,omitempty"`
	PolicyVersionID      string `json:"policy_version_id,omitempty"`
	WorkflowID           string `json:"workflow_id,omitempty"`
	ImmutableAfterStatus string `json:"immutable_after_status,omitempty"`

	// Lifecycle
	Version    int       `json:"version"`
	RecordedAt time.Time `json:"recorded_at"`
	CreatedAt  time.Time `json:"created_at"`
	CreatedBy  string    `json:"created_by,omitempty"`
	UpdatedAt  time.Time `json:"updated_at"`
	UpdatedBy  string    `json:"updated_by,omitempty"`
}

// ─── Validation ─────────────────────────────────────────────────────────────

func (cl *PartnerCostLine) Validate() error {
	if cl.TenantID == "" {
		return ErrMissingTenantID
	}
	if cl.PartnerID == "" {
		return ErrMissingPartnerID
	}
	if !ValidSettlementTypes[cl.SettlementType] {
		return ErrInvalidSettlementType
	}
	if cl.CurrencyCode == "" {
		return ErrMissingCurrency
	}
	if cl.CostAmountMinorUnits < 0 {
		return ErrInvalidAmount
	}
	if cl.SharePercentage != nil {
		pct, err := strconv.ParseFloat(*cl.SharePercentage, 64)
		if err != nil || pct < 0 || pct > 100 {
			return ErrInvalidSharePct
		}
	}
	return nil
}

// ─── Factory Methods ────────────────────────────────────────────────────────

// Record creates a new partner cost line in ACTIVE status.
func (cl *PartnerCostLine) Record(id, tenantID, brandID, partnerID, partnerName, ratedChargeID, settlementType string, costMinorUnits int64, revenueMinorUnits *int64, sharePct *string, currencyCode, roundingPolicyID, settlementPeriod, fxRateID, fxRateSource string, fxRateTimestamp *time.Time, policyVersionID, createdBy string) (*CostLineEvent, error) {
	cl.ID = id
	cl.TenantID = tenantID
	cl.BrandID = brandID
	cl.PartnerID = partnerID
	cl.PartnerName = partnerName
	cl.RatedChargeID = ratedChargeID
	cl.SettlementType = settlementType
	cl.Status = StatusActive
	cl.CostAmountMinorUnits = costMinorUnits
	cl.RevenueAmountMinorUnits = revenueMinorUnits
	cl.SharePercentage = sharePct
	cl.CurrencyCode = currencyCode
	cl.RoundingPolicyID = roundingPolicyID
	cl.SettlementPeriod = settlementPeriod
	cl.FxRateID = fxRateID
	cl.FxRateSource = fxRateSource
	cl.FxRateTimestamp = fxRateTimestamp
	cl.PolicyVersionID = policyVersionID
	cl.ImmutableAfterStatus = StatusActive
	cl.Version = 1
	now := time.Now().UTC()
	cl.RecordedAt = now
	cl.CreatedAt = now
	cl.CreatedBy = createdBy
	cl.UpdatedAt = now
	cl.UpdatedBy = createdBy
	cl.DataResidencyRegion = "us-east-1"

	if err := cl.Validate(); err != nil {
		return nil, err
	}

	return &CostLineEvent{
		CostLineID:           cl.ID,
		TenantID:             cl.TenantID,
		EventType:            "PartnerCostRecorded",
		PartnerID:            cl.PartnerID,
		SettlementType:       cl.SettlementType,
		CostAmountMinorUnits: cl.CostAmountMinorUnits,
		CurrencyCode:         cl.CurrencyCode,
		Timestamp:            cl.RecordedAt,
	}, nil
}

// Reverse creates a reversal entry (Class A: correction by reversal only).
// The original line status transitions to REVERSED and a new reversal line is returned.
func (cl *PartnerCostLine) Reverse(reversalID, reason, updatedBy string) (*PartnerCostLine, *CostLineEvent, error) {
	if cl.Status == StatusReversed {
		return nil, nil, ErrAlreadyReversed
	}
	if cl.ReversedCostLineID != "" {
		return nil, nil, ErrReversalOfReversal
	}

	// Mark original as REVERSED
	cl.Status = StatusReversed
	cl.UpdatedBy = updatedBy
	cl.UpdatedAt = time.Now().UTC()

	// Create reversal line (negative of original)
	reversal := &PartnerCostLine{
		ID:                      reversalID,
		TenantID:                cl.TenantID,
		BrandID:                 cl.BrandID,
		CountryCode:             cl.CountryCode,
		JurisdictionCode:        cl.JurisdictionCode,
		DataResidencyRegion:     cl.DataResidencyRegion,
		PartnerID:               cl.PartnerID,
		PartnerName:             cl.PartnerName,
		RatedChargeID:           cl.RatedChargeID,
		SettlementType:          cl.SettlementType,
		Status:                  StatusActive,
		CostAmountMinorUnits:    -cl.CostAmountMinorUnits,
		RevenueAmountMinorUnits: negateInt64Ptr(cl.RevenueAmountMinorUnits),
		SharePercentage:         cl.SharePercentage,
		CurrencyCode:            cl.CurrencyCode,
		RoundingPolicyID:        cl.RoundingPolicyID,
		SettlementPeriod:        cl.SettlementPeriod,
		FxRateID:                cl.FxRateID,
		FxRateSource:            cl.FxRateSource,
		FxRateTimestamp:         cl.FxRateTimestamp,
		PolicyVersionID:         cl.PolicyVersionID,
		ReversedCostLineID:      cl.ID,
		ReversalReason:          reason,
		ImmutableAfterStatus:    StatusActive,
		Version:                 1,
		RecordedAt:              time.Now().UTC(),
		CreatedAt:               time.Now().UTC(),
		CreatedBy:               updatedBy,
		UpdatedAt:               time.Now().UTC(),
		UpdatedBy:               updatedBy,
	}

	event := &CostLineEvent{
		CostLineID:           reversalID,
		TenantID:             cl.TenantID,
		EventType:            "PartnerCostReversed",
		PartnerID:            cl.PartnerID,
		SettlementType:       cl.SettlementType,
		CostAmountMinorUnits: -cl.CostAmountMinorUnits,
		CurrencyCode:         cl.CurrencyCode,
		Timestamp:            reversal.RecordedAt,
	}

	return reversal, event, nil
}

func negateInt64Ptr(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := -*p
	return &v
}
