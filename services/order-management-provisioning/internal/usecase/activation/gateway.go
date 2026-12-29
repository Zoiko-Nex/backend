package activation

import (
	"context"
	"errors"
	"fmt"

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
