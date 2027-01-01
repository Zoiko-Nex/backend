// Package activation is the retail order-to-activation saga (approved
// 2026-12-18): one record per retail order, from an authorised order with a
// reserved SIM to a line confirmed active on authoritative provider evidence.
//
// The record is the saga's durable state. Every step is resumable from it, so
// an interruption at any point — a crash between the provider call and the
// state change, a lost response, a restart — is recovered by reading the
// provider's state, never by sending the activation again blind.
package activation

import (
	"context"
	"errors"
	"time"
)

// Status is the activation's own lifecycle.
const (
	// StatusSIMReserved: the order is in PROVISIONING and a verified SIM is
	// held for it. The activation has not been seen to reach the provider.
	StatusSIMReserved = "SIM_RESERVED"
	// StatusSubmitted: the activation reached (or may have reached) the
	// provider. Only provider evidence moves it on.
	StatusSubmitted = "SUBMITTED"
	// StatusActive: confirmed on authoritative evidence; provisioning
	// ACTIVATED, SIM ACTIVATED with its MSISDN, order ACTIVE. Terminal.
	StatusActive = "ACTIVE"
	// StatusFailed: definitely not applied. Terminal.
	StatusFailed = "FAILED"
	// StatusRequiresAttention: unresolved past its deadline. The SIM stays
	// reserved, the worker keeps reading the provider's state at a slower
	// cadence, and an operator is alerted by event.
	StatusRequiresAttention = "REQUIRES_ATTENTION"
)

// Failure codes (failure_code) a retail integration can branch on.
const (
	FailurePlanMappingInvalid = "PLAN_MAPPING_INVALID"
	FailureProviderRejected   = "PROVIDER_REJECTED"
	FailureRequestInvalid     = "PROVIDER_REQUEST_INVALID"
	// FailureCarrierCodeMismatch (issue #230): at dispatch the gateway's
	// resolved provider codes differed from the activation's verified
	// snapshot, could not be verified (Transatel billing), or the snapshot was
	// missing. Nothing was sent.
	FailureCarrierCodeMismatch = "CARRIER_CODE_MISMATCH"
)

// Carrier verification of an activation (carrier_verification, issue #230).
const (
	// CarrierVerified: at submission the catalogue's verified codes were read
	// and the gateway confirmed its mappings resolve to them. The snapshot is
	// sent with the activation and checked again before dispatch.
	CarrierVerified = "VERIFIED"
	// CarrierGrandfathered: accepted before migration 000016. Completes as it
	// was accepted, without expected codes. Never set by the application.
	CarrierGrandfathered = "GRANDFATHERED"
)

// Provider statuses reported by the Integration Ecosystem's activation status
// read (provider_status).
const (
	ProviderNotSent        = "NOT_SENT"
	ProviderInProgress     = "IN_PROGRESS"
	ProviderPending        = "PENDING"
	ProviderOutcomeUnknown = "OUTCOME_UNKNOWN"
	ProviderRejected       = "REJECTED"
	ProviderConfirmed      = "CONFIRMED"
)

// SIM provider verification states (sim_records.provider_verification).
const (
	SIMUnverified = "UNVERIFIED"
	SIMVerified   = "VERIFIED"
	SIMRejected   = "REJECTED"
)

var (
	ErrNotFound = errors.New("order activation not found")
	// ErrExternalReferenceConflict: the reference was already used for a
	// different request.
	ErrExternalReferenceConflict = errors.New("external_order_reference was already used for a different order")
	ErrNoSIMAvailable            = errors.New("no verified SIM is available for this brand and SIM type")
	// ErrSIMNotAvailable: the named ICCID is not a verified, unassigned SIM of
	// this brand.
	ErrSIMNotAvailable = errors.New("the requested SIM is not available for activation")
	ErrPlanMapping     = errors.New("the product has no API activation route with plan and billing references for this brand")
	ErrPaymentMismatch = errors.New("the payment authorisation does not cover the order total exactly")
	ErrPaymentMissing  = errors.New("a payment authorisation (provider and reference) is required before activation")
	// ErrPaymentReferenceReused: the PSP authorisation already backs another
	// order (of any tenant). One authorisation pays for one activation.
	ErrPaymentReferenceReused = errors.New("this payment authorisation reference has already been used for another order")
	ErrBrandRequired          = errors.New("a brand-scoped credential is required: the activation is resolved per brand")
	ErrUnavailable            = errors.New("activation is not available: the provider gateway is not configured for this brand")
	ErrVersionConflict        = errors.New("order activation changed concurrently")

	// Issue #230: carrier-code verification at submission. Each is returned
	// before anything is written.
	ErrCarrierCodesNotVerified = errors.New("the product has no verified carrier and billing codes for this brand in Product Catalogue")
	ErrProviderMappingMismatch = errors.New("the provider codes the gateway resolves for this product's route differ from its verified carrier codes")
	// ErrProviderBillingUnverifiable: the brand's provider bills by a value
	// that is not product-specific (Transatel), so no product's billing code
	// can be verified. Refused until a product-specific billing mapping exists.
	ErrProviderBillingUnverifiable    = errors.New("the provider's billing value is not product-specific, so the product's billing code cannot be verified")
	ErrCarrierVerificationUnavailable = errors.New("carrier-code verification is unavailable: Product Catalogue or the provider gateway could not be asked")
)

// EmergencyAddress is the optional US E911 address.
type EmergencyAddress struct {
	Street1    string `json:"street1"`
	Street2    string `json:"street2,omitempty"`
	City       string `json:"city"`
	State      string `json:"state"`
	PostalCode string `json:"postal_code"`
}

// Activation is one retail activation.
type Activation struct {
	ActivationID           string
	TenantID               string
	BrandID                string
	ExternalOrderReference string
	RequestFingerprint     string

	OrderID        string
	ProvisioningID string
	SIMID          string
	ICCID          string // from the reserved SIM, not stored on this table
	CustomerID     string
	AccountID      string
	ProductID      string
	SIMType        string

	PlanReference    string
	BillingReference string
	PostalCode       string
	EmergencyAddress *EmergencyAddress

	// Carrier snapshot (issue #230). Set once, at submission; immutable.
	CarrierVerification         string
	ExpectedProviderPlan        string
	ExpectedProviderBillingCode string
	CatalogueMappingFingerprint string
	CatalogueMappingVerifiedAt  *time.Time
	CarrierCodesVerifiedAt      *time.Time

	PaymentProvider         string
	PaymentAuthorizationRef string
	PaymentAmountMinor      int64
	PaymentCurrency         string

	Status                string
	ProviderStatus        string
	ProviderTransactionID string
	ProviderResultCode    string
	ConfirmedBy           string
	MSISDN                string
	FailureCode           string
	FailureReason         string
	Checks                int
	NextCheckAt           time.Time
	DeadlineAt            time.Time
	SubmittedAt           *time.Time
	ConfirmedAt           *time.Time

	CountryCode         string
	JurisdictionCode    string
	DataResidencyRegion string
	Version             int
	CorrelationID       string
	TraceID             string
	CreatedBy           string
	UpdatedBy           string
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// Terminal reports whether nothing further will change the activation.
func (a *Activation) Terminal() bool {
	return a.Status == StatusActive || a.Status == StatusFailed
}

// Event is the payload of ordering.order_activation.*.v1. It carries no
// ICCID or MSISDN in full: consumers that need them read the record.
type Event struct {
	ActivationID           string    `json:"activation_id"`
	TenantID               string    `json:"tenant_id"`
	BrandID                string    `json:"brand_id"`
	ExternalOrderReference string    `json:"external_order_reference"`
	OrderID                string    `json:"order_id"`
	ProvisioningID         string    `json:"provisioning_id"`
	SIMID                  string    `json:"sim_id,omitempty"`
	Status                 string    `json:"status"`
	ProviderStatus         string    `json:"provider_status,omitempty"`
	ProviderTransactionID  string    `json:"provider_transaction_id,omitempty"`
	ConfirmedBy            string    `json:"confirmed_by,omitempty"`
	MSISDNLast4            string    `json:"msisdn_last4,omitempty"`
	FailureCode            string    `json:"failure_code,omitempty"`
	EventType              string    `json:"event_type"`
	DataResidencyRegion    string    `json:"data_residency_region"`
	CorrelationID          string    `json:"correlation_id"`
	Timestamp              time.Time `json:"timestamp"`
}

// Event names.
const (
	EventAccepted          = "ordering.order_activation.accepted.v1"
	EventSubmitted         = "ordering.order_activation.submitted.v1"
	EventActivated         = "ordering.order_activation.activated.v1"
	EventFailed            = "ordering.order_activation.failed.v1"
	EventAttentionRequired = "ordering.order_activation.attention_required.v1"
)

// NewEvent builds the event for the activation's current state.
func (a *Activation) NewEvent(eventType string) *Event {
	last4 := a.MSISDN
	if len(last4) > 4 {
		last4 = last4[len(last4)-4:]
	}
	return &Event{
		ActivationID: a.ActivationID, TenantID: a.TenantID, BrandID: a.BrandID,
		ExternalOrderReference: a.ExternalOrderReference, OrderID: a.OrderID, ProvisioningID: a.ProvisioningID,
		SIMID: a.SIMID, Status: a.Status, ProviderStatus: a.ProviderStatus,
		ProviderTransactionID: a.ProviderTransactionID, ConfirmedBy: a.ConfirmedBy, MSISDNLast4: last4,
		FailureCode: a.FailureCode, EventType: eventType, DataResidencyRegion: a.DataResidencyRegion,
		CorrelationID: a.CorrelationID, Timestamp: a.UpdatedAt,
	}
}

// ReservedSIM is the SIM a reservation took.
type ReservedSIM struct {
	SIMID string
	ICCID string
}

// SIMReservation asks for a SIM for one activation.
type SIMReservation struct {
	TenantID, BrandID, SIMType string
	// ICCID, when set, names the SIM the customer holds (a physical SIM sold
	// in the retail order). Otherwise the oldest verified SIM is taken.
	ICCID                                          string
	OrderID, ProvisioningID, CustomerID, AccountID string
	Actor                                          string
}

// InventorySIM is one SIM of a staged import.
type InventorySIM struct {
	ICCID   string
	SIMType string
	EID     string
}

// ImportOutcome is what an import did with each ICCID.
type ImportOutcome struct {
	// Added SIMs are new UNVERIFIED INVENTORY of the brand.
	Added int
	// AlreadyHeld ICCIDs belong to this brand already and were left exactly
	// as they are (verification, reservation and custody unchanged).
	AlreadyHeld []string
	// HeldElsewhere ICCIDs belong to another tenant or to another brand of
	// this tenant and were refused. Which one is not disclosed.
	HeldElsewhere []string
}

// SIMVerification records the carrier check of one ICCID.
type SIMVerification struct {
	ICCID  string
	Result string // SIMVerified or SIMRejected
	// Reference is the evidence: the Integration Ecosystem invocation id of
	// the carrier read, or the approved carrier export it was reconciled
	// against.
	Reference string
}

// MonthOrders is one month (UTC) of a brand: the orders made, and the lines whose
// activation the carrier confirmed.
type MonthOrders struct {
	Month    string `json:"month"` // YYYY-MM
	Orders   int64  `json:"orders"`
	NewLines int64  `json:"new_lines"`
}

// Figures of a brand. The rest is how it stands now.
type Figures struct {
	Months         []MonthOrders `json:"months"`
	LinesActive    int64         `json:"lines_active"`
	LinesSuspended int64         `json:"lines_suspended"`
	SIMsInStock    int64         `json:"sims_in_stock"`
	// LinesInternal are the group's own lines; the other figures leave them out.
	LinesInternal int64 `json:"lines_internal"`
}

// InventorySummary counts a brand's SIMs by status and verification.
type InventorySummary struct {
	Status       string `json:"status"`
	Verification string `json:"provider_verification"`
	SIMType      string `json:"sim_type"`
	Count        int    `json:"count"`
}

// Repository persists activations and the SIM inventory operations the saga
// needs. Every method is tenant-scoped by its arguments.
type Repository interface {
	Create(ctx context.Context, a *Activation) error
	Get(ctx context.Context, tenantID, activationID string) (*Activation, error)
	GetByExternalReference(ctx context.Context, tenantID, brandID, ref string) (*Activation, error)
	// GetForUpdate locks the record for the rest of the transaction.
	GetForUpdate(ctx context.Context, tenantID, activationID string) (*Activation, error)
	// Update writes the mutable fields when the version matches, and
	// increments it; ErrVersionConflict otherwise.
	Update(ctx context.Context, a *Activation) error
	// ClaimDue returns up to limit unresolved activations whose check is due,
	// across tenants, pushing each one's next check out by lease so another
	// worker does not take it meanwhile.
	ClaimDue(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]*Activation, error)

	// ReserveSIM takes a verified, unassigned SIM (INVENTORY → ASSIGNED) for
	// the activation, under SKIP LOCKED: concurrent reservations never take
	// the same SIM.
	ReserveSIM(ctx context.Context, r SIMReservation) (*ReservedSIM, error)
	// ActivateSIM moves the reserved SIM to ACTIVATED with its MSISDN.
	ActivateSIM(ctx context.Context, tenantID, simID, msisdn, evidenceRef, actor string) error
	// ReleaseSIM returns the reserved SIM to INVENTORY. keepVerified is false
	// when the provider's answer casts doubt on the SIM itself, so it is not
	// reserved again until re-verified.
	ReleaseSIM(ctx context.Context, tenantID, simID string, keepVerified bool, actor string) error
	// ImportSIMs adds SIMs as UNVERIFIED INVENTORY of the brand, idempotently.
	// The database holds each ICCID for exactly one SIM record
	// (uq_sim_records_iccid_global), so an ICCID is never stock of two tenants
	// or brands: one the brand already holds is left exactly as it is, one held
	// elsewhere is refused, and a concurrent import of the same ICCID waits for
	// the other and then finds it. No per-ICCID lock is taken, so the size of
	// an import is not bounded by PostgreSQL's lock table.
	ImportSIMs(ctx context.Context, tenantID, brandID, batchRef, jurisdiction, actor string, sims []InventorySIM) (ImportOutcome, error)
	// HeldElsewhere reports which ICCIDs another tenant holds and which
	// another brand of this tenant holds (and nothing about the holder). It
	// is a snapshot for classifying a staged batch; ImportSIMs is the
	// authority when stock is written.
	HeldElsewhere(ctx context.Context, tenantID, brandID string, iccids []string) (otherTenant, otherBrand []string, err error)
	// VerifySIM records the carrier check of an INVENTORY SIM of the brand.
	// It returns false when the ICCID is not an unassigned SIM of the brand.
	VerifySIM(ctx context.Context, tenantID, brandID string, v SIMVerification, actor string) (bool, error)
	// Figures counts a brand's months from start up to end, and its lines now.
	Figures(ctx context.Context, tenantID, brandID string, start, end time.Time) (*Figures, error)
	InventorySummary(ctx context.Context, tenantID, brandID string) ([]InventorySummary, error)
}
