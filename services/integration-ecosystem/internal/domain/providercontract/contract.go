// Package providercontract is the canonical, supplier-agnostic contract that
// ED-2026-08 §6 (D-4) requires: a southbound anti-corruption boundary isolating
// ZoikoNex domains and tenants from provider-specific request and response
// schemas.
//
//	Tenant / ZoikoNex Domain API  (TMF-aligned where v3.0 assigns it)
//	        ↓
//	Canonical ZoikoNex Provider Contract   ← this package
//	        ↓
//	Integration & Ecosystem capability
//	        ↓
//	Provider Adapter / Anti-Corruption Layer   ← internal/adapter/*
//	        ↓
//	Supplier API
//
// Two rules govern everything here, and both are load-bearing:
//
//   - §6: "Do not expose supplier-specific models northbound." Nothing in this
//     package may name a provider, mention a provider's field names, or carry a
//     provider-shaped payload. A caller writes canonical JSON and never learns
//     which supplier served it.
//   - §6: this is NOT a TM Forum Open API and must not be documented as one. It
//     is an internal contract; TMF alignment belongs to the northbound domain
//     APIs, not here.
//
// Why it matters commercially: before this existed, a caller sent Stripe-shaped
// JSON through a generic passthrough. The routing was provider-agnostic but the
// payload was not, so changing gateway would have broken every caller — the
// portability was nominal.
package providercontract

import (
	"errors"
	"fmt"
	"strings"
)

// ContractVersion is the version of the canonical contract itself, independent of
// any provider's API version. Callers pin this; adapters declare which contract
// versions they satisfy.
const ContractVersion = "1.0"

// Capability is a provider category. Values match integration.connectors'
// connector_type so a canonical request can be routed to a registered connection.
type Capability string

const (
	CapabilityPayment   Capability = "PAYMENT_GATEWAY"
	CapabilityTax       Capability = "TAX_PROVIDER"
	CapabilityKYC       Capability = "KYC_VENDOR"
	CapabilityMessaging Capability = "ANALYTICS"
	// CapabilityProvisioning is an MVNE / MVNO-enablement platform: subscriber
	// lifecycle, SIM and eSIM activation, number portability, plan and feature
	// provisioning. Matches connector_type MVNE_PLATFORM (migration 000019).
	CapabilityProvisioning Capability = "MVNE_PLATFORM"
)

// ─── Money (CLAUDE.md §16, ED-2026-08 §4.5) ──────────────────────────────────

// Money is the canonical monetary value. Integer minor units only — never a
// float, per the platform money standard.
//
// §4.5 and §6.1 both state that an adapter "may transform representation but must
// not alter the economic amount". Some providers want minor units, some want a
// decimal string, some want a different exponent. Converting representation is
// the adapter's job; changing the value is a defect, and AssertPreserved below
// exists so that defect is caught rather than reasoned about.
type Money struct {
	// AmountMinorUnits is the amount in the currency's smallest unit: 4999 = 49.99
	// for a 2-exponent currency. Do not assume 2 — JPY is 0, KWD is 3.
	AmountMinorUnits int64 `json:"amount_minor_units"`
	// CurrencyCode is ISO 4217, uppercase.
	CurrencyCode string `json:"currency_code"`
	// RoundingPolicyID identifies the policy applied upstream, carried so a
	// downstream reconciliation can reproduce the arithmetic.
	RoundingPolicyID string `json:"rounding_policy_id,omitempty"`
}

var (
	ErrCurrencyRequired = errors.New("currency_code is required and must be a 3-letter ISO 4217 code")
	ErrAmountNegative   = errors.New("amount_minor_units must not be negative")
	ErrAmountAltered    = errors.New("adapter changed the amount it was given; adapters must pass amounts through unchanged") // ED-2026-08 §6.1
)

func (m Money) Validate() error {
	if len(m.CurrencyCode) != 3 || strings.ToUpper(m.CurrencyCode) != m.CurrencyCode {
		return ErrCurrencyRequired
	}
	if m.AmountMinorUnits < 0 {
		return ErrAmountNegative
	}
	return nil
}

// AssertPreserved reports whether a value survived an adapter round trip
// unchanged. Representation may differ; the economic amount may not.
func AssertPreserved(before, after Money) error {
	if before.AmountMinorUnits != after.AmountMinorUnits ||
		!strings.EqualFold(before.CurrencyCode, after.CurrencyCode) {
		return fmt.Errorf("%w: %d %s became %d %s",
			ErrAmountAltered,
			before.AmountMinorUnits, before.CurrencyCode,
			after.AmountMinorUnits, after.CurrencyCode)
	}
	return nil
}

// ─── Canonical error taxonomy (§6.1) ─────────────────────────────────────────

// ErrorCode is the canonical failure vocabulary. Adapters map every
// provider-specific error onto one of these, so a caller never switches on a
// provider's error string — that would be a supplier-specific model leaking
// northbound just as surely as a payload field would.
type ErrorCode string

const (
	// ErrCodeDeclined — the provider understood and refused on the merits. A
	// business outcome, not a fault: no retry will change it.
	ErrCodeDeclined ErrorCode = "DECLINED"
	// ErrCodeInvalidRequest — the canonical request was malformed or incomplete.
	ErrCodeInvalidRequest ErrorCode = "INVALID_REQUEST"
	// ErrCodeAuthentication — our credential was rejected. Operator action.
	ErrCodeAuthentication ErrorCode = "AUTHENTICATION_FAILED"
	// ErrCodeRateLimited — the provider throttled us.
	ErrCodeRateLimited ErrorCode = "RATE_LIMITED"
	// ErrCodeProviderUnavailable — provider-side fault or timeout.
	ErrCodeProviderUnavailable ErrorCode = "PROVIDER_UNAVAILABLE"
	// ErrCodeDuplicate — the provider recognised a replay. Usually success in
	// disguise: the original request took effect.
	ErrCodeDuplicate ErrorCode = "DUPLICATE_REQUEST"
	// ErrCodeUnsupported — the capability or operation is not available on this
	// provider.
	ErrCodeUnsupported ErrorCode = "UNSUPPORTED_OPERATION"
	// ErrCodeUnmapped — the adapter could not classify the provider's error. A
	// defect in the adapter, deliberately visible rather than silently coerced
	// into a retryable class.
	ErrCodeUnmapped ErrorCode = "UNMAPPED_PROVIDER_ERROR"
	// ErrCodeNotFound — the resource the request referred to does not exist at
	// the provider. Distinct from a decline: nothing was refused on the merits,
	// there was simply nothing there.
	ErrCodeNotFound ErrorCode = "RESOURCE_NOT_FOUND"
	// ErrCodeOutcomeUnknown — the request was transmitted and we do not know
	// whether it took effect (INT-API-016).
	//
	// This is not a synonym for "failed", and treating it as one is how a
	// provisioning integration double-activates a SIM or double-submits a port.
	// The only correct response is to query provider state or reconcile before
	// deciding to retry or compensate. It is therefore NOT retryable: retrying is
	// precisely the thing that must not happen automatically.
	ErrCodeOutcomeUnknown ErrorCode = "OUTCOME_UNKNOWN"
)

// Error is a canonical failure. ProviderCode and ProviderMessage are diagnostic
// only: they are surfaced for support, never for a caller to branch on.
type Error struct {
	Code            ErrorCode `json:"code"`
	Message         string    `json:"message"`
	Retryable       bool      `json:"retryable"`
	ProviderCode    string    `json:"provider_code,omitempty"`
	ProviderMessage string    `json:"provider_message,omitempty"`
	// Reason is a stable, documented refinement of Code that callers may branch
	// on (issue #230: PROVIDER_CODE_MISMATCH, BILLING_CODE_UNVERIFIABLE).
	Reason string `json:"reason,omitempty"`
}

func (e *Error) Error() string {
	if e.ProviderCode != "" {
		return fmt.Sprintf("%s: %s (provider: %s)", e.Code, e.Message, e.ProviderCode)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Retryability is derived from the code, not chosen per call, so two adapters
// cannot disagree about whether the same canonical failure is worth retrying.
func (c ErrorCode) Retryable() bool {
	switch c {
	case ErrCodeRateLimited, ErrCodeProviderUnavailable:
		return true
	default:
		// Declines, auth failures, invalid requests, duplicates, missing
		// resources, unmapped errors and unknown outcomes are all pointless or
		// unsafe to retry. Two default to non-retryable on purpose rather than by
		// omission: unmapped, because retrying something we could not classify
		// risks repeating a side effect, and outcome-unknown, because a retry is
		// exactly what INT-API-016 forbids until provider state has been queried.
		return false
	}
}

// NewError builds a canonical error with retryability derived from the code.
func NewError(code ErrorCode, message, providerCode, providerMessage string) *Error {
	return &Error{
		Code:            code,
		Message:         message,
		Retryable:       code.Retryable(),
		ProviderCode:    providerCode,
		ProviderMessage: providerMessage,
	}
}

// ─── Payment authorization ───────────────────────────────────────────────────

// PaymentAuthorizeRequest is the canonical request to authorize a payment.
//
// Note what is absent: no provider name, no provider field names, no nested
// provider object. A caller expressing intent this way is unaffected by which
// gateway serves it.
type PaymentAuthorizeRequest struct {
	// IdempotencyKey is mandatory. A payment authorization is not safe to repeat,
	// so the provider must be able to recognise a replay (P1-4).
	IdempotencyKey string `json:"idempotency_key"`
	Amount         Money  `json:"amount"`
	// PaymentMethodToken is a provider-agnostic handle previously vaulted by the
	// provider. Raw card data never crosses this boundary — P1-8 keeps it inside
	// the PCI tokenization boundary.
	PaymentMethodToken string `json:"payment_method_token"`
	// Capture true authorizes and captures in one step; false authorizes only.
	Capture bool `json:"capture"`
	// Reference is our own identifier, echoed to the provider for reconciliation.
	Reference string `json:"reference,omitempty"`
	// Description appears on the customer's statement where the provider supports it.
	Description string `json:"description,omitempty"`
	// CustomerRef is the tenant's customer identifier, not the provider's.
	CustomerRef string `json:"customer_ref,omitempty"`
	// Metadata is opaque key/value carried through where the provider supports it.
	Metadata map[string]string `json:"metadata,omitempty"`
}

func (r *PaymentAuthorizeRequest) Validate() error {
	if strings.TrimSpace(r.IdempotencyKey) == "" {
		return NewError(ErrCodeInvalidRequest,
			"idempotency_key is required: a payment authorization must not be repeatable", "", "")
	}
	if err := r.Amount.Validate(); err != nil {
		return NewError(ErrCodeInvalidRequest, err.Error(), "", "")
	}
	if strings.TrimSpace(r.PaymentMethodToken) == "" {
		return NewError(ErrCodeInvalidRequest,
			"payment_method_token is required: raw card data must never cross this boundary", "", "")
	}
	return nil
}

// PaymentStatus is the canonical authorization outcome.
type PaymentStatus string

const (
	PaymentAuthorized PaymentStatus = "AUTHORIZED"
	PaymentCaptured   PaymentStatus = "CAPTURED"
	PaymentPending    PaymentStatus = "PENDING"
	PaymentDeclined   PaymentStatus = "DECLINED"
	// PaymentRequiresAction covers 3-D Secure and equivalents.
	PaymentRequiresAction PaymentStatus = "REQUIRES_ACTION"
)

// PaymentAuthorizeResponse is the canonical result.
type PaymentAuthorizeResponse struct {
	Status PaymentStatus `json:"status"`
	// ProviderReference is the provider's own id for the authorization. Opaque to
	// the caller, but required for reconciliation and refunds.
	ProviderReference string `json:"provider_reference"`
	Amount            Money  `json:"amount"`
	// AuthorizedAt is the provider's timestamp in RFC3339, where supplied.
	AuthorizedAt string `json:"authorized_at,omitempty"`
	// NextActionURL is set when Status is REQUIRES_ACTION.
	NextActionURL string `json:"next_action_url,omitempty"`
	// DeclineReason is canonical, not the provider's string.
	DeclineReason string `json:"decline_reason,omitempty"`
}

// ─── Tax calculation ─────────────────────────────────────────────────────────

// TaxCalculateRequest is the canonical tax request. Provider-neutral so the same
// call serves SureTax, CereTax or an internal rules engine.
type TaxCalculateRequest struct {
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	// Jurisdiction is the resolved jurisdiction code, decided by Domain 10 before
	// this call. The adapter does not resolve jurisdiction.
	Jurisdiction string `json:"jurisdiction"`
	// TransactionType is a canonical telecom transaction class.
	TransactionType string        `json:"transaction_type"`
	CustomerType    string        `json:"customer_type,omitempty"`
	LineItems       []TaxLineItem `json:"line_items"`
}

// TaxLineItem is one taxable line.
type TaxLineItem struct {
	SKU    string `json:"sku"`
	Amount Money  `json:"amount"`
	// Quantity defaults to 1 when zero.
	Quantity int64 `json:"quantity,omitempty"`
}

// TaxCalculateResponse carries the decision plus the provenance §P1-7 requires:
// which provider answered and under which rule version.
type TaxCalculateResponse struct {
	TaxDecisionReference string          `json:"tax_decision_reference,omitempty"`
	RuleVersion          string          `json:"rule_version,omitempty"`
	LineItems            []TaxLineResult `json:"line_items"`
	TotalTax             Money           `json:"total_tax"`
}

// TaxLineResult is the per-line outcome.
type TaxLineResult struct {
	SKU       string `json:"sku"`
	TaxAmount Money  `json:"tax_amount"`
}

func (r *TaxCalculateRequest) Validate() error {
	if strings.TrimSpace(r.Jurisdiction) == "" {
		return NewError(ErrCodeInvalidRequest, "jurisdiction is required", "", "")
	}
	if len(r.LineItems) == 0 {
		return NewError(ErrCodeInvalidRequest, "at least one line item is required", "", "")
	}
	for i, li := range r.LineItems {
		if err := li.Amount.Validate(); err != nil {
			return NewError(ErrCodeInvalidRequest,
				fmt.Sprintf("line item %d: %s", i, err.Error()), "", "")
		}
	}
	return nil
}

// ─── Operations ──────────────────────────────────────────────────────────────

// Operation names the canonical action. These are the values a caller uses; the
// adapter maps each to a provider path and verb.
type Operation string

const (
	OpPaymentAuthorize Operation = "payment.authorize"
	OpTaxCalculate     Operation = "tax.calculate"
)

// CapabilityOf reports which capability an operation belongs to, so the gateway
// can resolve a connector without the caller naming one.
func CapabilityOf(op Operation) (Capability, error) {
	switch op {
	case OpPaymentAuthorize:
		return CapabilityPayment, nil
	case OpTaxCalculate:
		return CapabilityTax, nil
	default:
		if IsProvisioning(op) {
			return CapabilityProvisioning, nil
		}
		if IsBroadband(op) {
			return CapabilityFixedBroadband, nil
		}
		return "", NewError(ErrCodeUnsupported,
			fmt.Sprintf("operation %q is not part of canonical contract v%s", op, ContractVersion), "", "")
	}
}
