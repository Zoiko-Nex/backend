package activation

import (
	"context"
	"errors"
	"fmt"
	"time"

	domain "zoikonex/order-management-provisioning/internal/domain/activation"
)

// ProviderGateway is the Integration Ecosystem's canonical SIM activation and
// its status read, as Order Management uses them. Order Management never
// talks to a carrier; the gateway resolves the brand's own connector from the
// credential it calls with.
type ProviderGateway interface {
	// Configured reports whether the gateway can be called for the brand.
	Configured(tenantID, brandID string) bool
	// ActivateSIM sends the activation once per IdempotencyKey. Its answer is
	// acceptance only.
	ActivateSIM(ctx context.Context, tenantID, brandID string, req ActivationRequest) (*ActivationAccepted, error)
	// ActivationStatus reads what is known of the activation sent under key.
	ActivationStatus(ctx context.Context, tenantID, brandID, key, iccid string) (*ProviderStatus, error)
	// ValidateActivationMapping asks the gateway, read-only, whether the
	// route's canonical references resolve to the expected provider codes
	// (issue #230). Nothing is sent and no key is claimed.
	ValidateActivationMapping(ctx context.Context, tenantID, brandID string, req MappingCheck) (*MappingCheckResult, error)
}

// MappingCheck is the read-only activation-mapping validation (issue #230).
type MappingCheck struct {
	PlanReference               string
	BillingReference            string
	ExpectedProviderPlan        string
	ExpectedProviderBillingCode string
}

// MappingCheckResult is the gateway's answer. It carries no provider value.
type MappingCheckResult struct {
	Result           string
	MismatchedFields []string
}

// Validation results. Only MappingMatch lets an activation proceed.
const (
	MappingMatch               = "MATCH"
	MappingMismatch            = "MISMATCH"
	MappingUnmapped            = "UNMAPPED"
	MappingBillingUnverifiable = "BILLING_UNVERIFIABLE"
)

// VerifiedCarrierCodes is a product's verified carrier mapping as Product
// Catalogue reports it to Order Management's own catalogue credential.
type VerifiedCarrierCodes struct {
	ProductID           string
	BrandID             string
	Status              string
	CarrierMappingState string
	CarrierCode         string
	BillingCode         string
	MappingFingerprint  string
	MappingVerifiedAt   time.Time
}

// CarrierCodeSource reads verified carrier codes from Product Catalogue with
// Order Management's own per-brand machine credential (scope exactly
// catalogue:carrier_codes:read), never a caller's token (issue #230).
type CarrierCodeSource interface {
	// Configured reports whether a catalogue credential exists for the brand.
	Configured(tenantID, brandID string) bool
	// VerifiedCarrierCodes returns the product's verified codes, or
	// domain.ErrCarrierCodesNotVerified, or an error wrapping
	// domain.ErrCarrierVerificationUnavailable.
	VerifiedCarrierCodes(ctx context.Context, tenantID, brandID, productID string) (*VerifiedCarrierCodes, error)
}

// ActivationRequest is the canonical activation.
type ActivationRequest struct {
	IdempotencyKey   string
	ICCID            string
	PlanReference    string
	BillingReference string
	PostalCode       string
	EmergencyAddress *domain.EmergencyAddress
	CorrelationID    string
	// ExpectedProviderPlan and ExpectedProviderBillingCode are the activation's
	// verified snapshot (issue #230); empty for a GRANDFATHERED activation.
	ExpectedProviderPlan        string
	ExpectedProviderBillingCode string
}

// ActivationAccepted is the gateway's acceptance.
type ActivationAccepted struct {
	ProviderReference string
	InvocationID      string
	Replayed          bool
}

// ProviderStatus is the gateway's activation status.
type ProviderStatus struct {
	Status                string // domain.Provider* values
	ConfirmedBy           string
	MSISDN                string
	ProviderTransactionID string
	ProviderResultCode    string
	InvocationID          string
	Detail                string
}

// GatewayError is a refusal from the gateway with its canonical error code.
type GatewayError struct {
	HTTPStatus int
	Code       string
	Message    string
	Retryable  bool
	// Reason is the gateway's stable details.reason, when it gives one.
	Reason string
}

func (e *GatewayError) Error() string {
	return fmt.Sprintf("provider gateway: %d %s: %s", e.HTTPStatus, e.Code, e.Message)
}

// Canonical gateway error codes Order Management acts on.
const (
	GatewayInvalidRequest = "INVALID_REQUEST"
	GatewayDeclined       = "DECLINED"
	GatewayUnsupported    = "UNSUPPORTED_OPERATION"
)

// Stable reasons the gateway gives with INVALID_REQUEST (issue #230).
const (
	GatewayReasonProviderCodeMismatch    = "PROVIDER_CODE_MISMATCH"
	GatewayReasonBillingCodeUnverifiable = "BILLING_CODE_UNVERIFIABLE"
)

func gatewayReason(err error) string {
	var ge *GatewayError
	if errors.As(err, &ge) {
		return ge.Reason
	}
	return ""
}

// ErrGatewayUnavailable: the gateway could not be reached or is not
// configured. Nothing is known to have been sent.
var ErrGatewayUnavailable = errors.New("provider gateway unavailable")

// GatewayCode is the canonical code of a gateway refusal, or "".
func GatewayCode(err error) string {
	var ge *GatewayError
	if errors.As(err, &ge) {
		return ge.Code
	}
	return ""
}
