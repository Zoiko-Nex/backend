package providercontract

import (
	"context"
	"strings"
)

// Expected provider codes (issue #230).
//
// Order Management records, from Product Catalogue, the carrier and billing
// codes a product was verified against. It sends them with a SIM activation
// (and first to the read-only validation endpoint), and the gateway compares
// them with the provider values its own mappings resolve for the canonical
// plan and billing references. A difference refuses the activation before
// anything reaches the provider.

// Reasons carried with an INVALID_REQUEST refusal of expected codes. Stable:
// callers branch on them.
const (
	// ReasonProviderCodeMismatch: a resolved provider value differs from the
	// expected one, or a reference has no registered mapping.
	ReasonProviderCodeMismatch = "PROVIDER_CODE_MISMATCH"
	// ReasonBillingCodeUnverifiable: the provider's billing value is not
	// product-specific (Transatel: a connector-wide activation profile and rate
	// plan), so no product's billing code can be verified against it. Refused
	// until a product-specific billing mapping exists.
	ReasonBillingCodeUnverifiable = "BILLING_CODE_UNVERIFIABLE"
)

// Validation results.
const (
	MappingMatch                = "MATCH"
	MappingMismatch             = "MISMATCH"
	MappingUnmapped             = "UNMAPPED"
	MappingBillingUnverifiable  = "BILLING_UNVERIFIABLE"
	MismatchFieldPlan           = "plan"
	MismatchFieldBillingCode    = "billing_code"
	maxExpectedProviderCodeSize = 128
)

// SIMActivationResolution is what an adapter's mappings resolve a SIM
// activation's canonical references to.
type SIMActivationResolution struct {
	ProviderPlan        string
	ProviderBillingCode string
	// BillingCodeProductSpecific is false when the provider's billing value
	// does not depend on the product, so it cannot be verified per product.
	BillingCodeProductSpecific bool
}

// SIMActivationResolver is implemented by an adapter that can resolve a SIM
// activation's references without building or sending anything. Its Build
// must use the same resolution, so the read-only validation and the dispatch
// agree.
type SIMActivationResolver interface {
	ResolveSIMActivation(ctx context.Context, planReference, billingReference string) (*SIMActivationResolution, error)
}

// SIMActivationMappingCheck is the read-only validation request.
type SIMActivationMappingCheck struct {
	PlanReference               string `json:"plan_reference"`
	BillingReference            string `json:"billing_reference"`
	ExpectedProviderPlan        string `json:"expected_provider_plan"`
	ExpectedProviderBillingCode string `json:"expected_provider_billing_code"`
}

// SIMActivationMappingResult is the validation answer. It never carries a
// provider value.
type SIMActivationMappingResult struct {
	Result           string   `json:"result"`
	MismatchedFields []string `json:"mismatched_fields"`
	Provider         string   `json:"provider"`
	ContractVersion  string   `json:"contract_version"`
}

func validExpectedCode(v string) bool {
	if v == "" || len(v) > maxExpectedProviderCodeSize || v != strings.TrimSpace(v) {
		return false
	}
	for _, r := range v {
		if r < ' ' || r == 0x7f {
			return false
		}
	}
	return true
}

// validateExpectedCodes checks a pair of expected codes. Both or neither; when
// present each must be a printable single-line value and neither may be one
// of the blocked internal SKUs.
func validateExpectedCodes(plan, billing string, required bool) error {
	if plan == "" && billing == "" && !required {
		return nil
	}
	if plan == "" || billing == "" {
		return NewError(ErrCodeInvalidRequest,
			"expected_provider_plan and expected_provider_billing_code are given together or not at all", "", "")
	}
	if !validExpectedCode(plan) || !validExpectedCode(billing) {
		return NewError(ErrCodeInvalidRequest,
			"expected provider codes must be printable single-line values of at most 128 characters", "", "")
	}
	if IsBlockedManualReference(plan) || IsBlockedManualReference(billing) {
		return NewError(ErrCodeInvalidRequest,
			"DXT0001 and DXT0002 are internal SKUs and are never accepted as an expected provider code", "", "")
	}
	return nil
}

// Validate checks a validation request: all four values are required.
func (c *SIMActivationMappingCheck) Validate() error {
	if strings.TrimSpace(c.PlanReference) == "" || strings.TrimSpace(c.BillingReference) == "" {
		return NewError(ErrCodeInvalidRequest, "plan_reference and billing_reference are required", "", "")
	}
	if IsBlockedManualReference(c.PlanReference) || IsBlockedManualReference(c.BillingReference) {
		return NewError(ErrCodeInvalidRequest,
			"DXT0001 and DXT0002 are internal SKUs and are never accepted as a plan_reference or billing_reference", "", "")
	}
	return validateExpectedCodes(c.ExpectedProviderPlan, c.ExpectedProviderBillingCode, true)
}

// CompareExpectedCodes compares resolved provider values with expected ones.
// It returns the result and the fields that differ. A billing value that is
// not product-specific is never a match.
func CompareExpectedCodes(res *SIMActivationResolution, expectedPlan, expectedBilling string) (string, []string) {
	mismatched := []string{}
	if res == nil {
		return MappingUnmapped, mismatched
	}
	if strings.TrimSpace(res.ProviderPlan) != expectedPlan {
		mismatched = append(mismatched, MismatchFieldPlan)
	}
	if !res.BillingCodeProductSpecific {
		return MappingBillingUnverifiable, mismatched
	}
	if strings.TrimSpace(res.ProviderBillingCode) != expectedBilling {
		mismatched = append(mismatched, MismatchFieldBillingCode)
	}
	if len(mismatched) > 0 {
		return MappingMismatch, mismatched
	}
	return MappingMatch, mismatched
}

// VerifyExpectedCodes is the dispatch-time check: nil when the request carries
// no expected codes or they match, otherwise an INVALID_REQUEST refusal with a
// stable reason. The refusal names no code value.
func VerifyExpectedCodes(res *SIMActivationResolution, req *SIMActivateRequest) error {
	if req == nil || !req.HasExpectedCodes() {
		return nil
	}
	switch result, fields := CompareExpectedCodes(res, req.ExpectedProviderPlan, req.ExpectedProviderBillingCode); result {
	case MappingMatch:
		return nil
	case MappingBillingUnverifiable:
		return NewReasonedError(ErrCodeInvalidRequest, ReasonBillingCodeUnverifiable,
			"the provider's billing value is not product-specific, so the expected billing code cannot be verified; the activation is refused")
	default:
		return NewReasonedError(ErrCodeInvalidRequest, ReasonProviderCodeMismatch,
			"provider code mapping mismatch ("+strings.Join(fields, ", ")+"): the resolved provider values differ from the expected codes; nothing was sent")
	}
}

// HasExpectedCodes reports whether the activation carries expected codes.
func (r *SIMActivateRequest) HasExpectedCodes() bool {
	return r.ExpectedProviderPlan != "" || r.ExpectedProviderBillingCode != ""
}

// NewReasonedError is NewError with a stable reason.
func NewReasonedError(code ErrorCode, reason, message string) *Error {
	e := NewError(code, message, "", "")
	e.Reason = reason
	return e
}
