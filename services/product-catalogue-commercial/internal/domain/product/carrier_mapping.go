package product

import (
	"errors"
	"strings"
	"time"
)

// Carrier mapping and sellability (issue #226).
//
// An item a carrier must provision (for example a DriverX Voice Boost add-on)
// cannot be sold until four facts are recorded against its carrier mapping:
// carrier proof received, mapping verified, an end-to-end test passed, and
// commercial approval. Sellability is derived from those facts here and,
// independently, by the database's generated catalogue.products.sellable
// column (migration 000004); nothing accepts a caller's "sellable" value.
//
// carrier_code, billing_code and internal_sku are three separate values, each
// recorded explicitly. Nothing here derives one from another, from the product
// name or from a SKU sequence.

// Carrier mapping states.
const (
	// MappingUnmapped is the default: no verified carrier mapping.
	MappingUnmapped = "UNMAPPED"
	// MappingVerified: the carrier and billing codes were verified against
	// recorded carrier proof.
	MappingVerified = "VERIFIED"
	// MappingExemptLegacy marks a non-ADDON/VAS product that existed before
	// migration 000004. Only that migration sets it; no product can become
	// exempt afterwards, through this package or in the database.
	MappingExemptLegacy = "EXEMPT_LEGACY"
)

// End-to-end test results.
const (
	EndToEndNotRun = "NOT_RUN"
	EndToEndPassed = "PASSED"
	EndToEndFailed = "FAILED"
)

// Sellability conditions, reported in this order when missing.
const (
	ConditionCarrierMapping     = "CARRIER_MAPPING"
	ConditionCarrierProof       = "CARRIER_PROOF"
	ConditionMappingVerified    = "MAPPING_VERIFIED"
	ConditionEndToEndTest       = "END_TO_END_TEST"
	ConditionCommercialApproval = "COMMERCIAL_APPROVAL"
)

const (
	maxSKULength       = 64
	maxCodeLength      = 128
	maxReferenceLength = 255
)

var (
	ErrMappingCodesRequired = errors.New("carrier_code and billing_code are both required")
	ErrInvalidMappingValue  = errors.New("internal_sku, carrier_code and billing_code must be printable with no spaces (at most 64 characters for the SKU, 128 for a code)")
	// ErrBlockedManualReference: DXT0001 and DXT0002 are internal SKUs. They are
	// never accepted where a carrier or billing code is expected.
	ErrBlockedManualReference = errors.New("DXT0001 and DXT0002 are internal SKUs and are never accepted as a carrier or billing code")
	ErrCodeIsInternalSKU      = errors.New("a carrier or billing code equal to the item's internal SKU is refused: codes are recorded from the carrier and billing system, never copied from the SKU")
	ErrNoMappingRecorded      = errors.New("record the carrier and billing codes before recording carrier proof, verification, an end-to-end test or commercial approval")
	ErrCarrierProofRequired   = errors.New("the mapping cannot be verified before carrier proof is recorded")
	ErrReferenceRequired      = errors.New("a reference to the recorded proof, test or approval is required (printable, at most 255 characters)")
	ErrInvalidEndToEndResult  = errors.New("end-to-end test result must be PASSED or FAILED")
	ErrMissingActor           = errors.New("the recording actor is required")
)

// blockedManualReferences are internal SKUs that never provision an item when
// supplied manually (issue #226): DriverX Voice Boost add-on SKUs.
var blockedManualReferences = map[string]bool{"DXT0001": true, "DXT0002": true}

// IsBlockedManualReference reports whether v is one of the internal SKUs that
// must never be accepted as a carrier, billing or plan reference.
func IsBlockedManualReference(v string) bool {
	return blockedManualReferences[strings.ToUpper(strings.TrimSpace(v))]
}

// CarrierMapping is a product's carrier mapping and the facts recorded against it.
type CarrierMapping struct {
	InternalSKU string
	CarrierCode string
	BillingCode string
	State       string

	CarrierProofRef        string
	CarrierProofRecordedAt *time.Time
	CarrierProofRecordedBy string

	VerifiedAt *time.Time
	VerifiedBy string

	EndToEndResult     string
	EndToEndRef        string
	EndToEndRecordedAt *time.Time
	EndToEndRecordedBy string

	CommercialApprovalRef string
	CommercialApprovedAt  *time.Time
	CommercialApprovedBy  string

	// StoredSellable is the database's generated sellable value when the
	// mapping was read from it; nil otherwise. Sellable requires it too, so a
	// disagreement between this package and the database refuses the sale.
	StoredSellable *bool
}

// NewCarrierMapping is the mapping every new product starts with.
func NewCarrierMapping() CarrierMapping {
	return CarrierMapping{State: MappingUnmapped, EndToEndResult: EndToEndNotRun}
}

func (m CarrierMapping) hasCodes() bool {
	return m.CarrierCode != "" && m.BillingCode != ""
}

// MissingConditions lists the sellability conditions not yet met, in a fixed
// order. An EXEMPT_LEGACY product has none.
func (m CarrierMapping) MissingConditions() []string {
	if m.State == MappingExemptLegacy {
		return nil
	}
	missing := []string{}
	if !m.hasCodes() {
		missing = append(missing, ConditionCarrierMapping)
	}
	if m.CarrierProofRef == "" {
		missing = append(missing, ConditionCarrierProof)
	}
	if m.State != MappingVerified || m.VerifiedAt == nil {
		missing = append(missing, ConditionMappingVerified)
	}
	if m.EndToEndResult != EndToEndPassed {
		missing = append(missing, ConditionEndToEndTest)
	}
	if m.CommercialApprovalRef == "" {
		missing = append(missing, ConditionCommercialApproval)
	}
	return missing
}

// Sellable reports whether every condition is met and, when the mapping was
// read from the database, the database agrees.
func (m CarrierMapping) Sellable() bool {
	if m.StoredSellable != nil && !*m.StoredSellable {
		return false
	}
	return len(m.MissingConditions()) == 0
}

func printable(v string, max int) bool {
	if v == "" || len(v) > max {
		return false
	}
	for _, r := range v {
		if r <= ' ' || r == 0x7f {
			return false
		}
	}
	return true
}

func validReference(v string) bool {
	if v == "" || len(v) > maxReferenceLength {
		return false
	}
	for _, r := range v {
		if r < ' ' || r == 0x7f {
			return false
		}
	}
	return true
}

func (p *Product) mappingEvent(eventType string) *ProductEvent {
	p.UpdatedAt = time.Now().UTC()
	sellable := p.Mapping.Sellable()
	return &ProductEvent{
		ProductID: p.ProductID, TenantID: p.TenantID, BrandID: p.BrandID,
		EventType: eventType, CarrierMappingState: p.Mapping.State, Sellable: &sellable,
		Timestamp: p.UpdatedAt,
	}
}

// RecordCarrierMapping records the item's internal SKU (optional) and its
// carrier and billing codes (both required), exactly as given. Every fact
// recorded against a previous mapping is discarded and the mapping is UNMAPPED
// again; an EXEMPT_LEGACY product given a mapping leaves its exemption.
func (p *Product) RecordCarrierMapping(internalSKU, carrierCode, billingCode string) (*ProductEvent, error) {
	sku, carrier, billing := strings.TrimSpace(internalSKU), strings.TrimSpace(carrierCode), strings.TrimSpace(billingCode)
	if carrier == "" || billing == "" {
		return nil, ErrMappingCodesRequired
	}
	if (sku != "" && !printable(sku, maxSKULength)) || !printable(carrier, maxCodeLength) || !printable(billing, maxCodeLength) {
		return nil, ErrInvalidMappingValue
	}
	if IsBlockedManualReference(carrier) || IsBlockedManualReference(billing) {
		return nil, ErrBlockedManualReference
	}
	if sku != "" && (strings.EqualFold(carrier, sku) || strings.EqualFold(billing, sku)) {
		return nil, ErrCodeIsInternalSKU
	}
	m := NewCarrierMapping()
	m.InternalSKU, m.CarrierCode, m.BillingCode = sku, carrier, billing
	p.Mapping = m
	return p.mappingEvent("ProductCarrierMappingRecorded"), nil
}

// RecordCarrierProof records the reference to the carrier's proof of the
// mapping. New proof replaces old and withdraws any verification made against
// the old proof.
func (p *Product) RecordCarrierProof(reference, actor string, at time.Time) (*ProductEvent, error) {
	ref := strings.TrimSpace(reference)
	if err := p.canRecord(ref, actor); err != nil {
		return nil, err
	}
	at = at.UTC()
	p.Mapping.CarrierProofRef, p.Mapping.CarrierProofRecordedAt, p.Mapping.CarrierProofRecordedBy = ref, &at, actor
	p.Mapping.State, p.Mapping.VerifiedAt, p.Mapping.VerifiedBy = MappingUnmapped, nil, ""
	p.Mapping.StoredSellable = nil
	return p.mappingEvent("ProductCarrierProofRecorded"), nil
}

// VerifyCarrierMapping records that the codes were verified against the
// recorded carrier proof.
func (p *Product) VerifyCarrierMapping(actor string, at time.Time) (*ProductEvent, error) {
	if strings.TrimSpace(actor) == "" {
		return nil, ErrMissingActor
	}
	if !p.Mapping.hasCodes() {
		return nil, ErrNoMappingRecorded
	}
	if p.Mapping.CarrierProofRef == "" {
		return nil, ErrCarrierProofRequired
	}
	at = at.UTC()
	p.Mapping.State, p.Mapping.VerifiedAt, p.Mapping.VerifiedBy = MappingVerified, &at, actor
	p.Mapping.StoredSellable = nil
	return p.mappingEvent("ProductCarrierMappingVerified"), nil
}

// RecordEndToEndTest records an end-to-end test result (PASSED or FAILED) and
// its reference. A later result replaces an earlier one.
func (p *Product) RecordEndToEndTest(result, reference, actor string, at time.Time) (*ProductEvent, error) {
	res := strings.ToUpper(strings.TrimSpace(result))
	if res != EndToEndPassed && res != EndToEndFailed {
		return nil, ErrInvalidEndToEndResult
	}
	ref := strings.TrimSpace(reference)
	if err := p.canRecord(ref, actor); err != nil {
		return nil, err
	}
	at = at.UTC()
	p.Mapping.EndToEndResult, p.Mapping.EndToEndRef = res, ref
	p.Mapping.EndToEndRecordedAt, p.Mapping.EndToEndRecordedBy = &at, actor
	p.Mapping.StoredSellable = nil
	return p.mappingEvent("ProductEndToEndTestRecorded"), nil
}

// RecordCommercialApproval records the reference to the commercial approval.
func (p *Product) RecordCommercialApproval(reference, actor string, at time.Time) (*ProductEvent, error) {
	ref := strings.TrimSpace(reference)
	if err := p.canRecord(ref, actor); err != nil {
		return nil, err
	}
	at = at.UTC()
	p.Mapping.CommercialApprovalRef, p.Mapping.CommercialApprovedAt, p.Mapping.CommercialApprovedBy = ref, &at, actor
	p.Mapping.StoredSellable = nil
	return p.mappingEvent("ProductCommercialApprovalRecorded"), nil
}

func (p *Product) canRecord(ref, actor string) error {
	if strings.TrimSpace(actor) == "" {
		return ErrMissingActor
	}
	if !p.Mapping.hasCodes() {
		return ErrNoMappingRecorded
	}
	if !validReference(ref) {
		return ErrReferenceRequired
	}
	return nil
}
