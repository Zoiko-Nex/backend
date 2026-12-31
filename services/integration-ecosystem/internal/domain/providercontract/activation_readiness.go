package providercontract

import domcred "zoikonex/integration-ecosystem/internal/domain/credential"

// SIM activation readiness (issue #230 deployment gate).
//
// Order Management's deployment preflight asks, with each brand's own
// provider credential, whether that brand can take a verified retail
// activation. The answer resolves the connector and adapter exactly as an
// activation would, reports whether the provider can verify expected codes,
// and checks the credential store without reading the credential. Nothing is
// built or sent, no Idempotency-Key is claimed and no invocation is recorded.
//
// Each step is reported separately so that a missing or misconfigured
// connector can never be mistaken for a provider that does not support
// retail activation.

// Connector resolution results.
const (
	ReadinessConnectorOK        = "OK"
	ReadinessNoConnector        = "NO_CONNECTOR"
	ReadinessAmbiguousConnector = "AMBIGUOUS_CONNECTOR"
	ReadinessConnectorError     = "CONNECTOR_ERROR"
)

// Adapter results.
const (
	ReadinessAdapterOK = "OK"
	ReadinessNoAdapter = "NO_ADAPTER"
)

// Activation capability results. Only the last three describe a provider that
// does not support verified retail activation; the preflight requires such a
// brand to be declared excluded with the same reason.
const (
	ReadinessNotChecked = "NOT_CHECKED"
	// ActivationSupported: the adapter activates SIMs and verifies both
	// expected codes per product.
	ActivationSupported = "SUPPORTED"
	// ActivationVerificationUndeclared: the adapter resolves references but
	// does not declare whether it verifies billing codes. Treated as a defect,
	// never as an exclusion.
	ActivationVerificationUndeclared = "CODE_VERIFICATION_UNDECLARED"
	// ActivationUnsupported: the adapter does not implement SIM activation.
	ActivationUnsupported = "ACTIVATION_UNSUPPORTED"
	// ActivationCodeVerificationUnsupported: the adapter activates SIMs but
	// cannot resolve references without sending, so expected codes cannot be
	// verified and every verified activation is refused.
	ActivationCodeVerificationUnsupported = "CODE_VERIFICATION_UNSUPPORTED"
	// ActivationBillingCodeUnverifiable: the provider's billing value is not
	// product-specific (Transatel), so every verified activation is refused.
	ActivationBillingCodeUnverifiable = ReasonBillingCodeUnverifiable
)

// ExpectedCodeVerifier is implemented by an adapter that declares, as a fixed
// property, whether it can verify expected codes: ActivationSupported or
// ActivationBillingCodeUnverifiable. It must agree with what its
// ResolveSIMActivation reports in BillingCodeProductSpecific.
type ExpectedCodeVerifier interface {
	ExpectedCodeVerification() string
}

// SIMActivationReadiness is the readiness answer. It carries no credential,
// no credential path and no provider value.
type SIMActivationReadiness struct {
	Ready           bool                   `json:"ready"`
	Connector       string                 `json:"connector"`
	Adapter         string                 `json:"adapter"`
	Activation      string                 `json:"activation"`
	CredentialStore domcred.StoreReadiness `json:"credential_store"`
	Provider        string                 `json:"provider,omitempty"`
	ContractVersion string                 `json:"contract_version"`
}
