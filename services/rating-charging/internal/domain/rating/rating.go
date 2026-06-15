// Package rating defines the Rating & Charging domain aggregates.
//
// Two distinct code paths (ZN-ADR-008):
//
//  1. PREPAID (OCS): OCSReservation aggregate
//     - REQUESTED → RESERVED → AUTHORISED → DEBITED (terminal)
//     - REJECTED or TIMED_OUT (terminal) are the failure paths
//
//  2. POSTPAID (Offline): RatedCharge aggregate
//     - Rating engine reads rated_charge_id from normalised usage
//     - Appends a rated charge line (Class A, append-only)
//     - Accumulates into billing.bill_cycle_accumulations
//
// MONEY (ZN-ADR-011): ALL amounts are int64 minor units. float64 is BANNED.
// EVIDENCE (ZN-ADR-012): evidence_id must be populated before outbox write.
package rating

import (
	"errors"
	"fmt"
	"time"
)

// ─── OCS Reservation (Prepaid) ────────────────────────────────────────────────

var (
	ErrMissingTenantID        = errors.New("tenant_id is required")
	ErrMissingSubscriberID    = errors.New("subscriber_id is required")
	ErrMissingIdempotencyKey  = errors.New("idempotency_key is required (ZN-ADR-010)")
	ErrMissingCurrencyCode    = errors.New("currency_code is required")
	ErrNegativeAmount         = errors.New("amount_minor_units cannot be negative (ZN-ADR-011)")
	ErrInvalidTransition      = errors.New("invalid OCS reservation state transition")
	ErrVersionConflict        = errors.New("optimistic lock conflict: version mismatch (ZN-ADR-004)")
	ErrReservationExpired     = errors.New("OCS reservation has expired — debit cannot be applied")
	ErrMissingEvidenceID      = errors.New("evidence_id required before publishing OCS debit event (ZN-ADR-012)")
)

// OCS reservation lifecycle — ZN-ADR-008
const (
	OCSStatusRequested  = "REQUESTED"
	OCSStatusReserved   = "RESERVED"
	OCSStatusAuthorised = "AUTHORISED"
	OCSStatusDebited    = "DEBITED"
	OCSStatusRefunded   = "REFUND_ISSUED"
	OCSStatusRejected   = "REJECTED"
	OCSStatusTimedOut   = "TIMED_OUT"
)

var legalOCSTransitions = map[string][]string{
	OCSStatusRequested:  {OCSStatusReserved, OCSStatusRejected},
	OCSStatusReserved:   {OCSStatusAuthorised, OCSStatusTimedOut, OCSStatusRejected},
	OCSStatusAuthorised: {OCSStatusDebited, OCSStatusRefunded},
	OCSStatusDebited:    {}, // terminal
	OCSStatusRefunded:   {}, // terminal
	OCSStatusRejected:   {}, // terminal
	OCSStatusTimedOut:   {}, // terminal
}

// OCSReservation is the aggregate root for a prepaid OCS reserve/debit cycle.
//
// IDEMPOTENCY: IdempotencyKey is a UNIQUE constraint in the DB. Duplicate
// reservation requests return the existing reservation. The key is caller-supplied.
//
// EXPIRY: ExpiresAt is set on Reserve(). The debit job checks ExpiresAt before
// applying the debit. An expired reservation CANNOT be debited — use Expire() instead.
//
// MONEY (ZN-ADR-011): ReservedMinorUnits and DebitedMinorUnits are int64.
// The debited amount may differ from the reserved amount (partial usage).
type OCSReservation struct {
	ReservationID    string
	TenantID         string
	BrandID          string
	BalanceAccountID string
	SubscriberID     string
	AccountID        string
	CustomerID       string
	ProductID        string
	CatalogVersionID string

	// ADR-011: exact money — NEVER float
	ReservedMinorUnits int64
	DebitedMinorUnits  *int64 // nil until debited
	CurrencyCode       string
	RoundingPolicyID   string

	// Quota allowance (if quota-based rather than monetary)
	ReservedAllowance  *int64
	UsedAllowance      *int64
	AllowanceType      string

	Status string

	// Idempotency (ZN-ADR-010)
	IdempotencyKey string

	// Timing
	ReservedAt *time.Time
	ExpiresAt  *time.Time
	DebitedAt  *time.Time
	RefundedAt *time.Time

	// Class A
	PolicyVersionID string
	EvidenceID      string

	// Mandatory baseline
	DataResidencyRegion string
	JurisdictionCode    string
	Version             int
	SourceSystem        string
	CausationID         string
	CreatedBy           string
	UpdatedBy           string

	// Tracing
	CorrelationID string
	TraceID       string

	CreatedAt time.Time
	UpdatedAt time.Time
}

// OCSEvent is the domain event payload for OCS state changes.
type OCSEvent struct {
	ReservationID       string     `json:"reservation_id"`
	TenantID            string     `json:"tenant_id"`
	BrandID             string     `json:"brand_id"`
	SubscriberID        string     `json:"subscriber_id"`
	BalanceAccountID    string     `json:"balance_account_id"`
	Status              string     `json:"status"`
	ReservedMinorUnits  int64      `json:"reserved_minor_units"`
	DebitedMinorUnits   *int64     `json:"debited_minor_units,omitempty"`
	CurrencyCode        string     `json:"currency_code"`
	EventType           string     `json:"event_type"`
	IdempotencyKey      string     `json:"idempotency_key"`
	DataResidencyRegion string     `json:"data_residency_region"`
	JurisdictionCode    string     `json:"jurisdiction_code,omitempty"`
	CausationID         string     `json:"causation_id,omitempty"`
	CorrelationID       string     `json:"correlation_id,omitempty"`
	EvidenceID          string     `json:"evidence_id,omitempty"`
	ExpiresAt           *time.Time `json:"expires_at,omitempty"`
	Reason              string     `json:"reason,omitempty"`
	Timestamp           time.Time  `json:"timestamp"`
}

func (r *OCSReservation) Validate() error {
	if r.TenantID == "" {
		return ErrMissingTenantID
	}
	if r.SubscriberID == "" {
		return ErrMissingSubscriberID
	}
	if r.IdempotencyKey == "" {
		return ErrMissingIdempotencyKey
	}
	if r.CurrencyCode == "" {
		return ErrMissingCurrencyCode
	}
	if r.ReservedMinorUnits < 0 {
		return ErrNegativeAmount
	}
	if r.DataResidencyRegion == "" {
		return errors.New("data_residency_region required (ZN-ADR-007)")
	}
	return nil
}

func (r *OCSReservation) transition(to string) error {
	targets, ok := legalOCSTransitions[r.Status]
	if !ok {
		return fmt.Errorf("%w: unknown state %q", ErrInvalidTransition, r.Status)
	}
	for _, t := range targets {
		if t == to {
			r.Status = to
			r.Version++
			r.UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return fmt.Errorf("%w: %q → %q", ErrInvalidTransition, r.Status, to)
}

func (r *OCSReservation) event(eventType, reason string) *OCSEvent {
	return &OCSEvent{
		ReservationID:       r.ReservationID,
		TenantID:            r.TenantID,
		BrandID:             r.BrandID,
		SubscriberID:        r.SubscriberID,
		BalanceAccountID:    r.BalanceAccountID,
		Status:              r.Status,
		ReservedMinorUnits:  r.ReservedMinorUnits,
		DebitedMinorUnits:   r.DebitedMinorUnits,
		CurrencyCode:        r.CurrencyCode,
		EventType:           eventType,
		IdempotencyKey:      r.IdempotencyKey,
		DataResidencyRegion: r.DataResidencyRegion,
		JurisdictionCode:    r.JurisdictionCode,
		CausationID:         r.CausationID,
		CorrelationID:       r.CorrelationID,
		EvidenceID:          r.EvidenceID,
		ExpiresAt:           r.ExpiresAt,
		Reason:              reason,
		Timestamp:           r.UpdatedAt,
	}
}

// Request initialises a new OCS reservation request.
func (r *OCSReservation) Request(
	id, tenantID, brandID, balanceAccountID, subscriberID, accountID, customerID,
	productID, catalogVersionID, idempotencyKey, currencyCode, roundingPolicyID,
	dataResidencyRegion, jurisdictionCode,
	causationID, correlationID, traceID, sourceSystem, createdBy string,
	reservedMinorUnits int64,
) (*OCSEvent, error) {
	r.ReservationID = id
	r.TenantID = tenantID
	r.BrandID = brandID
	r.BalanceAccountID = balanceAccountID
	r.SubscriberID = subscriberID
	r.AccountID = accountID
	r.CustomerID = customerID
	r.ProductID = productID
	r.CatalogVersionID = catalogVersionID
	r.IdempotencyKey = idempotencyKey
	r.ReservedMinorUnits = reservedMinorUnits
	r.CurrencyCode = currencyCode
	r.RoundingPolicyID = roundingPolicyID
	r.Status = OCSStatusRequested
	r.DataResidencyRegion = dataResidencyRegion
	r.JurisdictionCode = jurisdictionCode
	r.Version = 1
	r.SourceSystem = sourceSystem
	r.CausationID = causationID
	r.CorrelationID = correlationID
	r.TraceID = traceID
	r.CreatedBy = createdBy
	r.UpdatedBy = createdBy
	r.CreatedAt = time.Now().UTC()
	r.UpdatedAt = time.Now().UTC()

	if err := r.Validate(); err != nil {
		return nil, err
	}

	return r.event("rating.charge.reservation_requested.v1", ""), nil
}

// Reserve transitions REQUESTED → RESERVED, locking the amount in the balance account.
// Sets expiry for the reservation (OCS sessions are time-bounded).
func (r *OCSReservation) Reserve(expiresAt time.Time, causationID, updatedBy string) (*OCSEvent, error) {
	r.CausationID = causationID
	r.UpdatedBy = updatedBy
	if err := r.transition(OCSStatusReserved); err != nil {
		return nil, err
	}
	now := r.UpdatedAt
	r.ReservedAt = &now
	r.ExpiresAt = &expiresAt
	return r.event("rating.charge.reserved.v1", ""), nil
}

// Authorise transitions RESERVED → AUTHORISED.
// Called when the network confirms the usage session has started.
func (r *OCSReservation) Authorise(causationID, updatedBy string) (*OCSEvent, error) {
	r.CausationID = causationID
	r.UpdatedBy = updatedBy
	if err := r.transition(OCSStatusAuthorised); err != nil {
		return nil, err
	}
	return r.event("rating.charge.authorised.v1", ""), nil
}

// Debit transitions AUTHORISED → DEBITED, recording the final charged amount.
// debitedMinorUnits may differ from reservedMinorUnits (partial usage).
// Requires evidenceID (ZN-ADR-012) — evidence must be recorded before this call.
func (r *OCSReservation) Debit(debitedMinorUnits int64, evidenceID, causationID, updatedBy string) (*OCSEvent, error) {
	if debitedMinorUnits < 0 {
		return nil, ErrNegativeAmount
	}
	if evidenceID == "" {
		return nil, ErrMissingEvidenceID
	}
	// Check expiry.
	if r.ExpiresAt != nil && time.Now().UTC().After(*r.ExpiresAt) {
		return nil, ErrReservationExpired
	}

	r.DebitedMinorUnits = &debitedMinorUnits
	r.EvidenceID = evidenceID
	r.CausationID = causationID
	r.UpdatedBy = updatedBy
	if err := r.transition(OCSStatusDebited); err != nil {
		return nil, err
	}
	now := r.UpdatedAt
	r.DebitedAt = &now
	return r.event("rating.charge.debited.v1", ""), nil
}

// Reject transitions REQUESTED/RESERVED → REJECTED (insufficient balance, policy block).
func (r *OCSReservation) Reject(reason, causationID, updatedBy string) (*OCSEvent, error) {
	r.CausationID = causationID
	r.UpdatedBy = updatedBy
	if err := r.transition(OCSStatusRejected); err != nil {
		return nil, err
	}
	return r.event("rating.charge.reservation_rejected.v1", reason), nil
}

// Expire transitions RESERVED → TIMED_OUT when the reservation window passes.
func (r *OCSReservation) Expire(causationID, updatedBy string) (*OCSEvent, error) {
	r.CausationID = causationID
	r.UpdatedBy = updatedBy
	if err := r.transition(OCSStatusTimedOut); err != nil {
		return nil, err
	}
	return r.event("rating.charge.reservation_timed_out.v1", ""), nil
}

// RefundIssue transitions AUTHORISED → REFUND_ISSUED (e.g. session cancelled before completion).
func (r *OCSReservation) RefundIssue(causationID, evidenceID, updatedBy string) (*OCSEvent, error) {
	r.CausationID = causationID
	r.EvidenceID = evidenceID
	r.UpdatedBy = updatedBy
	if err := r.transition(OCSStatusRefunded); err != nil {
		return nil, err
	}
	now := r.UpdatedAt
	r.RefundedAt = &now
	return r.event("rating.charge.refund_issued.v1", ""), nil
}

// ─── Rated Charge (Postpaid / Offline Rating) ────────────────────────────────

// RatedCharge is a Class A append-only record representing a single rated usage event.
// Once appended, NO field may be modified. Corrections via new rated charges only.
//
// CATALOG VERSION (ZN-ADR-008): CatalogVersionID MUST be the version active at
// UsageOccurredAt — never the current catalog version. This ensures historical
// reproducibility of rating decisions.
type RatedCharge struct {
	RatedChargeID      string
	TenantID           string
	BrandID            string
	NormalisedUsageID  string
	RawRecordID        string
	SubscriberID       string
	AccountID          string
	CustomerID         string
	ProductID          string
	CatalogVersionID   string // MUST be the version at UsageOccurredAt
	RatingRuleVersionID string

	// ADR-011: exact money — all minor units, NO float
	AmountMinorUnits     int64
	CurrencyCode         string
	RoundingPolicyID     string
	NetAmountMinorUnits  *int64
	TaxAmountMinorUnits  *int64
	GrossAmountMinorUnits *int64

	UsageType    string
	Quantity     string // decimal string (e.g. "1048576.0000") — avoids float
	QuantityUnit string

	TaxCategory          string
	PartnerCostReference string

	UsageOccurredAt time.Time
	RatedAt         time.Time

	// Bill cycle association (set when accumulation occurs)
	BillCycleID              string
	BillCycleAccumulationID  string

	// Class A
	PolicyVersionID string
	EvidenceID      string

	// Mandatory baseline
	DataResidencyRegion string
	JurisdictionCode    string
	SourceSystem        string
	CausationID         string
	CorrelationID       string
	TraceID             string

	Version   int
	CreatedAt time.Time
}

// RatedChargeEvent is the domain event for a newly rated charge.
type RatedChargeEvent struct {
	RatedChargeID       string    `json:"rated_charge_id"`
	TenantID            string    `json:"tenant_id"`
	BrandID             string    `json:"brand_id"`
	AccountID           string    `json:"account_id"`
	SubscriberID        string    `json:"subscriber_id"`
	AmountMinorUnits    int64     `json:"amount_minor_units"`
	CurrencyCode        string    `json:"currency_code"`
	UsageType           string    `json:"usage_type"`
	EventType           string    `json:"event_type"`
	DataResidencyRegion string    `json:"data_residency_region"`
	JurisdictionCode    string    `json:"jurisdiction_code,omitempty"`
	CausationID         string    `json:"causation_id,omitempty"`
	CorrelationID       string    `json:"correlation_id,omitempty"`
	EvidenceID          string    `json:"evidence_id,omitempty"`
	UsageOccurredAt     time.Time `json:"usage_occurred_at"`
	Timestamp           time.Time `json:"timestamp"`
}

// Append initialises a new RatedCharge record (Class A — no further mutations).
// Returns ErrMissingEvidenceID if evidenceID is empty.
func AppendRatedCharge(
	id, tenantID, brandID, normalisedUsageID, rawRecordID,
	subscriberID, accountID, customerID, productID,
	catalogVersionID, ratingRuleVersionID,
	currencyCode, roundingPolicyID, usageType, quantityUnit,
	taxCategory, partnerCostRef,
	dataResidencyRegion, jurisdictionCode,
	evidenceID, causationID, correlationID, traceID, sourceSystem string,
	amountMinorUnits int64,
	quantity string,
	usageOccurredAt time.Time,
) (*RatedCharge, *RatedChargeEvent, error) {
	if tenantID == "" {
		return nil, nil, ErrMissingTenantID
	}
	if amountMinorUnits < 0 {
		return nil, nil, ErrNegativeAmount
	}
	if evidenceID == "" {
		return nil, nil, ErrMissingEvidenceID
	}
	if catalogVersionID == "" {
		return nil, nil, errors.New("catalog_version_id is required and must be the version at usage time (ZN-ADR-008)")
	}

	now := time.Now().UTC()
	rc := &RatedCharge{
		RatedChargeID:       id,
		TenantID:            tenantID,
		BrandID:             brandID,
		NormalisedUsageID:   normalisedUsageID,
		RawRecordID:         rawRecordID,
		SubscriberID:        subscriberID,
		AccountID:           accountID,
		CustomerID:          customerID,
		ProductID:           productID,
		CatalogVersionID:    catalogVersionID,
		RatingRuleVersionID: ratingRuleVersionID,
		AmountMinorUnits:    amountMinorUnits,
		CurrencyCode:        currencyCode,
		RoundingPolicyID:    roundingPolicyID,
		UsageType:           usageType,
		Quantity:            quantity,
		QuantityUnit:        quantityUnit,
		TaxCategory:         taxCategory,
		PartnerCostReference: partnerCostRef,
		UsageOccurredAt:     usageOccurredAt,
		RatedAt:             now,
		DataResidencyRegion: dataResidencyRegion,
		JurisdictionCode:    jurisdictionCode,
		EvidenceID:          evidenceID,
		CausationID:         causationID,
		CorrelationID:       correlationID,
		TraceID:             traceID,
		SourceSystem:        sourceSystem,
		Version:             1,
		CreatedAt:           now,
	}

	ev := &RatedChargeEvent{
		RatedChargeID:       rc.RatedChargeID,
		TenantID:            rc.TenantID,
		BrandID:             rc.BrandID,
		AccountID:           rc.AccountID,
		SubscriberID:        rc.SubscriberID,
		AmountMinorUnits:    rc.AmountMinorUnits,
		CurrencyCode:        rc.CurrencyCode,
		UsageType:           rc.UsageType,
		EventType:           "rating.usage.rated.v1",
		DataResidencyRegion: rc.DataResidencyRegion,
		JurisdictionCode:    rc.JurisdictionCode,
		CausationID:         rc.CausationID,
		CorrelationID:       rc.CorrelationID,
		EvidenceID:          rc.EvidenceID,
		UsageOccurredAt:     rc.UsageOccurredAt,
		Timestamp:           now,
	}

	return rc, ev, nil
}

// BalanceAccount represents the prepaid balance aggregate.
type BalanceAccount struct {
	BalanceAccountID    string
	TenantID            string
	BrandID             string
	DataResidencyRegion string
	JurisdictionCode    string
	SubscriberID        string
	AccountID           string
	CustomerID          string
	ProductID           string

	BalanceMinorUnits  int64
	ReservedMinorUnits int64
	CurrencyCode       string

	AllowanceType      string
	AllowanceTotal     int64
	AllowanceUsed      int64
	AllowanceReserved  int64

	Status string

	Version   int
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (ba *BalanceAccount) AvailableMinorUnits() int64 {
	return ba.BalanceMinorUnits - ba.ReservedMinorUnits
}

