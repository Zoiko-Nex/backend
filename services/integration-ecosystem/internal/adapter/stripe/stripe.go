// Package stripe is the ED-2026-08 §6 anti-corruption layer for Stripe.
//
// This file is the ONLY place in ZoikoNex where Stripe's field names, encoding
// and error vocabulary may appear. Everything above the adapter boundary speaks
// providercontract; everything Stripe-shaped stops here.
//
// Stripe makes a useful reference adapter precisely because it is awkward: its
// API takes application/x-www-form-urlencoded with bracketed nested keys, not
// JSON. A caller sending canonical JSON never learns that.
package stripe

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// apiVersion pins the Stripe API version (§6.1 requires pinning plus deprecation
// monitoring). Sent as a header so a Stripe-side default change cannot silently
// alter behaviour.
const apiVersion = "2024-06-20"

// Operation names must exist in the connector's capability matrix. Registering
// them there is what authorises the call; naming them here only says which one
// this adapter needs.
const opAuthorize = "payment_intent_create"

// Adapter implements providercontract.Adapter for Stripe card acquiring.
type Adapter struct{}

func New() *Adapter { return &Adapter{} }

func (a *Adapter) Provider() string           { return "stripe" }
func (a *Adapter) Capability() pc.Capability  { return pc.CapabilityPayment }
func (a *Adapter) APIVersion() string         { return apiVersion }
func (a *Adapter) Operations() []pc.Operation { return []pc.Operation{pc.OpPaymentAuthorize} }

// Build translates a canonical authorization into a Stripe PaymentIntent create.
func (a *Adapter) Build(_ context.Context, op pc.Operation, canonical any) (*pc.ProviderCall, error) {
	if op != pc.OpPaymentAuthorize {
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("stripe adapter does not implement %q", op), "", "")
	}
	req, ok := canonical.(*pc.PaymentAuthorizeRequest)
	if !ok {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest,
			fmt.Sprintf("expected *PaymentAuthorizeRequest, got %T", canonical), "", "")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}

	// Representation changes here; the economic amount does not. Stripe happens to
	// use minor units, so this is a direct carry — but it is written as an explicit
	// mapping rather than an assumption, because a provider using a decimal string
	// would need conversion at exactly this line (§4.5, §6.1).
	form := url.Values{}
	form.Set("amount", strconv.FormatInt(req.Amount.AmountMinorUnits, 10))
	form.Set("currency", strings.ToLower(req.Amount.CurrencyCode))
	form.Set("payment_method", req.PaymentMethodToken)
	// confirm=true authorizes now; capture_method distinguishes auth-only from
	// auth-and-capture. Canonical `Capture` is one boolean; Stripe needs two fields.
	form.Set("confirm", "true")
	if req.Capture {
		form.Set("capture_method", "automatic")
	} else {
		form.Set("capture_method", "manual")
	}
	// Stripe would otherwise attempt redirect-based next actions, which a
	// server-to-server call cannot complete.
	form.Set("automatic_payment_methods[enabled]", "true")
	form.Set("automatic_payment_methods[allow_redirects]", "never")

	if req.Description != "" {
		form.Set("description", req.Description)
	}
	if req.Reference != "" {
		// Stripe has no first-class field for our reference, so it goes to
		// metadata — a mapping decision that belongs here, not in the contract.
		form.Set("metadata[zoikonex_reference]", req.Reference)
	}
	if req.CustomerRef != "" {
		form.Set("metadata[zoikonex_customer_ref]", req.CustomerRef)
	}
	for k, v := range req.Metadata {
		form.Set("metadata["+sanitizeMetadataKey(k)+"]", v)
	}

	return &pc.ProviderCall{
		OperationName:  opAuthorize,
		Body:           []byte(form.Encode()),
		ContentType:    "application/x-www-form-urlencoded",
		Headers:        map[string]string{"Stripe-Version": apiVersion},
		IdempotencyKey: req.IdempotencyKey,
	}, nil
}

// stripePaymentIntent is the subset of Stripe's response this adapter reads.
// Unexported on purpose: §6.1 forbids provider types escaping the boundary.
type stripePaymentIntent struct {
	ID         string `json:"id"`
	Object     string `json:"object"`
	Status     string `json:"status"`
	Amount     int64  `json:"amount"`
	Currency   string `json:"currency"`
	Created    int64  `json:"created"`
	NextAction *struct {
		RedirectToURL *struct {
			URL string `json:"url"`
		} `json:"redirect_to_url"`
	} `json:"next_action"`
	LastPaymentError *stripeError `json:"last_payment_error"`
}

type stripeError struct {
	Type        string `json:"type"`
	Code        string `json:"code"`
	DeclineCode string `json:"decline_code"`
	Message     string `json:"message"`
	Param       string `json:"param"`
}

type stripeErrorEnvelope struct {
	Error *stripeError `json:"error"`
}

// Parse translates Stripe's response into canonical types.
func (a *Adapter) Parse(_ context.Context, op pc.Operation, status int, body []byte) (any, error) {
	if op != pc.OpPaymentAuthorize {
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("stripe adapter does not implement %q", op), "", "")
	}

	// Non-2xx: Stripe returns its error envelope. A card decline arrives as HTTP
	// 402 with an error object, which is a business outcome rather than a fault —
	// mapErr classifies it as DECLINED and non-retryable.
	if status < 200 || status >= 300 {
		var env stripeErrorEnvelope
		if err := json.Unmarshal(body, &env); err != nil || env.Error == nil {
			return nil, pc.NewError(mapHTTPStatus(status),
				fmt.Sprintf("stripe returned HTTP %d with an unrecognised body", status),
				"", truncate(string(body)))
		}
		return nil, mapErr(status, env.Error)
	}

	var pi stripePaymentIntent
	if err := json.Unmarshal(body, &pi); err != nil {
		return nil, pc.NewError(pc.ErrCodeUnmapped,
			"stripe returned a 2xx body that could not be decoded", "", truncate(string(body)))
	}

	resp := &pc.PaymentAuthorizeResponse{
		ProviderReference: pi.ID,
		Amount: pc.Money{
			AmountMinorUnits: pi.Amount,
			// Stripe lower-cases currency; the canonical contract requires ISO 4217
			// uppercase, so normalise on the way out.
			CurrencyCode: strings.ToUpper(pi.Currency),
		},
	}
	if pi.Created > 0 {
		resp.AuthorizedAt = unixToRFC3339(pi.Created)
	}

	switch pi.Status {
	case "succeeded":
		resp.Status = pc.PaymentCaptured
	case "requires_capture":
		resp.Status = pc.PaymentAuthorized
	case "processing":
		resp.Status = pc.PaymentPending
	case "requires_action", "requires_confirmation":
		resp.Status = pc.PaymentRequiresAction
		if pi.NextAction != nil && pi.NextAction.RedirectToURL != nil {
			resp.NextActionURL = pi.NextAction.RedirectToURL.URL
		}
	case "requires_payment_method", "canceled":
		resp.Status = pc.PaymentDeclined
		resp.DeclineReason = canonicalDecline(pi.LastPaymentError)
	default:
		// An unrecognised status must not be reported as success. Surfacing it as
		// an adapter defect is safer than guessing.
		return nil, pc.NewError(pc.ErrCodeUnmapped,
			fmt.Sprintf("stripe returned unmapped payment_intent status %q", pi.Status),
			pi.Status, "")
	}
	return resp, nil
}

// mapErr classifies a Stripe error onto the canonical taxonomy. This mapping is
// the reason a caller never switches on a Stripe error code.
func mapErr(status int, e *stripeError) *pc.Error {
	switch e.Type {
	case "card_error":
		// The card was refused: a business outcome, never retried.
		return pc.NewError(pc.ErrCodeDeclined, declineMessage(e), stripeCode(e), e.Message)
	case "invalid_request_error":
		if e.Code == "idempotency_key_in_use" || e.Code == "idempotency_error" {
			return pc.NewError(pc.ErrCodeDuplicate,
				"stripe recognised this idempotency key: the original request already took effect",
				stripeCode(e), e.Message)
		}
		return pc.NewError(pc.ErrCodeInvalidRequest, e.Message, stripeCode(e), e.Message)
	case "authentication_error":
		return pc.NewError(pc.ErrCodeAuthentication,
			"stripe rejected the configured credential", stripeCode(e), e.Message)
	case "rate_limit_error":
		return pc.NewError(pc.ErrCodeRateLimited, "stripe throttled the request", stripeCode(e), e.Message)
	case "api_error", "api_connection_error":
		return pc.NewError(pc.ErrCodeProviderUnavailable, "stripe reported a provider-side fault", stripeCode(e), e.Message)
	default:
		// Fall back on the HTTP status rather than inventing a class.
		return pc.NewError(mapHTTPStatus(status),
			fmt.Sprintf("unmapped stripe error type %q", e.Type), stripeCode(e), e.Message)
	}
}

// mapHTTPStatus is the last resort when the error body is unusable.
func mapHTTPStatus(status int) pc.ErrorCode {
	switch {
	case status == 401 || status == 403:
		return pc.ErrCodeAuthentication
	case status == 402:
		return pc.ErrCodeDeclined
	case status == 429:
		return pc.ErrCodeRateLimited
	case status >= 500:
		return pc.ErrCodeProviderUnavailable
	case status >= 400:
		return pc.ErrCodeInvalidRequest
	default:
		return pc.ErrCodeUnmapped
	}
}

func stripeCode(e *stripeError) string {
	if e.DeclineCode != "" {
		return e.DeclineCode
	}
	return e.Code
}

// declineMessage produces a canonical, non-provider-specific decline description.
func declineMessage(e *stripeError) string {
	switch e.DeclineCode {
	case "insufficient_funds":
		return "the payment method has insufficient funds"
	case "expired_card":
		return "the payment method has expired"
	case "incorrect_cvc", "invalid_cvc":
		return "the payment method security code was incorrect"
	case "lost_card", "stolen_card", "pickup_card":
		return "the payment method was refused by the issuer"
	case "do_not_honor", "generic_decline", "":
		return "the payment method was declined by the issuer"
	default:
		return "the payment method was declined"
	}
}

func canonicalDecline(e *stripeError) string {
	if e == nil {
		return "the payment method was declined"
	}
	return declineMessage(e)
}

// sanitizeMetadataKey keeps a caller's metadata key from breaking out of the
// bracketed form encoding Stripe uses for nested values.
func sanitizeMetadataKey(k string) string {
	var b strings.Builder
	for _, r := range k {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	return b.String()
}

func truncate(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		return s[:200]
	}
	return s
}

// unixToRFC3339 renders a Stripe epoch timestamp in the canonical format.
func unixToRFC3339(sec int64) string {
	return time.Unix(sec, 0).UTC().Format(time.RFC3339)
}
