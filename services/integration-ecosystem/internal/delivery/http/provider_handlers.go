package http

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"zoikonex/integration-ecosystem/internal/delivery/http/mapper"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// Canonical provider contract endpoints — ED-2026-08 §6 / D-4.
//
// These are the routes a ZoikoNex domain or a tenant should use. The caller sends
// canonical JSON and never names a provider, a URL or a provider field, so the
// supplier behind a capability can be replaced without the caller changing.
//
// Contrast with POST /v1/connectors/{id}/invoke, which is the low-level
// passthrough: it names a connector and carries a provider-shaped payload. §6.2
// treats that as the stopgap for capabilities with no canonical operation yet;
// anything with a canonical operation should come through here instead.

func (h *HTTPHandler) providerGatewayReady(w http.ResponseWriter, r *http.Request) bool {
	if h.providerGateway == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "GATEWAY_NOT_CONFIGURED",
			"The canonical provider gateway is not configured on this deployment: set VAULT_ADDR (or ALLOW_DEV_CREDENTIALS for local development).")
		return false
	}
	return true
}

// AuthorizePayment godoc
// POST /v1/providers/payments/authorize
//
// Canonical payment authorization. Works against whichever payment connector the
// tenant has active — Stripe today, another gateway tomorrow, with no change here
// or in the caller.
func (h *HTTPHandler) AuthorizePayment(w http.ResponseWriter, r *http.Request) {
	if !h.providerGatewayReady(w, r) {
		return
	}

	var req pc.PaymentAuthorizeRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxInvokeBody)).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	// An Idempotency-Key header is accepted as an alternative to the body field, so
	// this route follows the same convention as every other mutating endpoint.
	if req.IdempotencyKey == "" {
		req.IdempotencyKey = r.Header.Get("Idempotency-Key")
	}

	result, err := h.providerGateway.Authorize(r.Context(), &req)
	if err != nil {
		h.writeCanonicalError(w, r, "AuthorizePayment", err)
		return
	}
	respond(w, http.StatusOK, result)
}

// CalculateTax godoc
// POST /v1/providers/tax/calculate
func (h *HTTPHandler) CalculateTax(w http.ResponseWriter, r *http.Request) {
	if !h.providerGatewayReady(w, r) {
		return
	}

	var req pc.TaxCalculateRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxInvokeBody)).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	if req.IdempotencyKey == "" {
		req.IdempotencyKey = r.Header.Get("Idempotency-Key")
	}

	result, err := h.providerGateway.CalculateTax(r.Context(), &req)
	if err != nil {
		h.writeCanonicalError(w, r, "CalculateTax", err)
		return
	}
	respond(w, http.StatusOK, result)
}

// GetProvisioningSubscriber godoc
// POST /v1/providers/provisioning/subscribers/lookup
//
// Canonical subscriber lookup (provisioning.subscriber.get). Read-only: no
// Idempotency-Key is required and nothing changes at the provider. POST rather
// than GET so the MSISDN/ICCID travel in the body, never in a URL that access
// logs and proxies record.
func (h *HTTPHandler) GetProvisioningSubscriber(w http.ResponseWriter, r *http.Request) {
	if !h.providerGatewayReady(w, r) {
		return
	}
	var req pc.SubscriberGetRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxInvokeBody)).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	result, err := h.providerGateway.GetSubscriber(r.Context(), &req)
	if err != nil {
		h.writeCanonicalErrorWith(w, r, "GetProvisioningSubscriber", err, provisioningStatus)
		return
	}
	out, ok := mapper.MapSubscriberLookup(result)
	if !ok {
		h.writeCanonicalErrorWith(w, r, "GetProvisioningSubscriber",
			pc.NewError(pc.ErrCodeUnmapped, "the gateway returned no subscriber response", "", ""), provisioningStatus)
		return
	}
	respond(w, http.StatusOK, out)
}

// GetProvisioningSubscriberUsage godoc
// POST /v1/providers/provisioning/subscribers/usage
//
// Canonical usage read (provisioning.subscriber.usage): a line's allowance
// buckets. Read-only; confined to registered test subscribers in UAT.
func (h *HTTPHandler) GetProvisioningSubscriberUsage(w http.ResponseWriter, r *http.Request) {
	if !h.providerGatewayReady(w, r) {
		return
	}
	var req pc.SubscriberUsageRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxInvokeBody)).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	result, err := h.providerGateway.GetSubscriberUsage(r.Context(), &req)
	if err != nil {
		h.writeCanonicalErrorWith(w, r, "GetProvisioningSubscriberUsage", err, provisioningStatus)
		return
	}
	out, ok := mapper.MapSubscriberUsage(result)
	if !ok {
		h.writeCanonicalErrorWith(w, r, "GetProvisioningSubscriberUsage",
			pc.NewError(pc.ErrCodeUnmapped, "the gateway returned no usage response", "", ""), provisioningStatus)
		return
	}
	respond(w, http.StatusOK, out)
}

// GetESIMCode godoc
// POST /v1/providers/provisioning/esims/code
//
// The code a phone scans to install one eSIM, as a picture. Read-only, never
// kept by this service or by anything on the way.
func (h *HTTPHandler) GetESIMCode(w http.ResponseWriter, r *http.Request) {
	if !h.providerGatewayReady(w, r) {
		return
	}
	var req pc.ESIMCodeRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxInvokeBody)).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	result, err := h.providerGateway.GetESIMCode(r.Context(), &req)
	if err != nil {
		h.writeCanonicalErrorWith(w, r, "GetESIMCode", err, provisioningStatus)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, http.StatusOK, result)
}

// GetProvisioningDevice godoc
// POST /v1/providers/provisioning/devices/lookup
//
// Canonical device capability lookup (provisioning.device.get). Read-only.
// Refused while the tenant's connection is in UAT on production: an IMEI or TAC
// cannot be validated against the registered test-subscriber allowlist.
func (h *HTTPHandler) GetProvisioningDevice(w http.ResponseWriter, r *http.Request) {
	if !h.providerGatewayReady(w, r) {
		return
	}
	var req pc.DeviceGetRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxInvokeBody)).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	result, err := h.providerGateway.GetDevice(r.Context(), &req)
	if err != nil {
		h.writeCanonicalErrorWith(w, r, "GetProvisioningDevice", err, provisioningStatus)
		return
	}
	out, ok := mapper.MapDeviceLookup(result)
	if !ok {
		h.writeCanonicalErrorWith(w, r, "GetProvisioningDevice",
			pc.NewError(pc.ErrCodeUnmapped, "the gateway returned no device response", "", ""), provisioningStatus)
		return
	}
	respond(w, http.StatusOK, out)
}

// provisioningStatus overrides the payment-oriented defaults for provisioning
// reads: a refusal is 422, not 402 (nothing is being paid for), and a resource
// the provider does not hold is 404.
func provisioningStatus(code pc.ErrorCode) (int, bool) {
	switch code {
	case pc.ErrCodeDeclined:
		return http.StatusUnprocessableEntity, true
	case pc.ErrCodeNotFound:
		return http.StatusNotFound, true
	}
	return 0, false
}

// writeCanonicalError maps the canonical error taxonomy onto HTTP.
//
// The mapping that matters: a DECLINE is 200-level business information in some
// designs, but here it is 402 — the request was well-formed and the provider
// refused it, which is neither our fault nor a retryable condition. Returning 200
// would make a decline look like a successful authorization to a careless caller.
func (h *HTTPHandler) writeCanonicalError(w http.ResponseWriter, r *http.Request, op string, err error) {
	h.writeCanonicalErrorWith(w, r, op, err, nil)
}

// writeCanonicalErrorWith is writeCanonicalError with an optional per-operation
// status override, consulted before the defaults.
// canonicalErrorDetails: provider_code and provider_message are diagnostic only
// and documented as unstable. reason, when present, is stable (issue #230).
func canonicalErrorDetails(canonical *pc.Error) map[string]any {
	details := map[string]any{
		"provider_code":    canonical.ProviderCode,
		"provider_message": canonical.ProviderMessage,
	}
	if canonical.Reason != "" {
		details["reason"] = canonical.Reason
	}
	return details
}

func (h *HTTPHandler) writeCanonicalErrorWith(w http.ResponseWriter, r *http.Request, op string, err error,
	override func(pc.ErrorCode) (int, bool)) {
	var canonical *pc.Error
	if !errors.As(err, &canonical) {
		// Anything not already canonical is a gateway defect rather than a provider
		// outcome, so it is logged and reported as internal.
		h.logger.ErrorContext(r.Context(), op+" returned a non-canonical error",
			slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR",
			"The provider gateway failed unexpectedly.")
		return
	}

	status := http.StatusBadGateway
	switch canonical.Code {
	case pc.ErrCodeInvalidRequest:
		status = http.StatusBadRequest
	case pc.ErrCodeDeclined:
		status = http.StatusPaymentRequired
	case pc.ErrCodeAuthentication:
		// 502, not 401: the tenant's own auth was fine — OUR credential for the
		// provider was rejected. A 401 here would tell the caller to re-authenticate,
		// which cannot help.
		status = http.StatusBadGateway
	case pc.ErrCodeRateLimited:
		status = http.StatusTooManyRequests
	case pc.ErrCodeDuplicate:
		status = http.StatusConflict
	case pc.ErrCodeUnsupported:
		status = http.StatusNotImplemented
	case pc.ErrCodeProviderUnavailable, pc.ErrCodeUnmapped:
		status = http.StatusBadGateway
	}
	if override != nil {
		if s, ok := override(canonical.Code); ok {
			status = s
		}
	}

	if canonical.Code == pc.ErrCodeUnmapped {
		// An unmapped provider error means an adapter needs extending. Surface it in
		// logs so it becomes a work item rather than a mystery in support tickets.
		h.logger.ErrorContext(r.Context(), "adapter could not classify a provider response",
			slog.String("operation", op),
			slog.String("provider_code", canonical.ProviderCode),
			slog.String("provider_message", canonical.ProviderMessage))
	}

	// The canonical error goes out with the platform envelope, carrying retryability
	// so a caller does not have to infer it from the status code.
	corrID := GetCorrelationID(r.Context())
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":           string(canonical.Code),
		"message":        canonical.Message,
		"retryable":      canonical.Retryable,
		"details":        canonicalErrorDetails(canonical),
		"correlation_id": corrID,
	})
}
