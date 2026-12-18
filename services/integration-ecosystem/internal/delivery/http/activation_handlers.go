package http

import (
	"encoding/json"
	"io"
	"net/http"

	"zoikonex/integration-ecosystem/internal/delivery/http/mapper"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// ActivateSIM godoc
// POST /v1/providers/provisioning/sims/activate
//
// Canonical SIM activation (provisioning.sim.activate) — the one provisioning
// write this gateway exposes. Sent at most once per Idempotency-Key; the answer
// is acceptance only. The outcome is read from the activation-status route,
// never inferred from this answer, and a request is never re-sent to learn it.
func (h *HTTPHandler) ActivateSIM(w http.ResponseWriter, r *http.Request) {
	if !h.providerGatewayReady(w, r) {
		return
	}
	var req pc.SIMActivateRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxInvokeBody)).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	if req.IdempotencyKey == "" {
		req.IdempotencyKey = r.Header.Get("Idempotency-Key")
	}
	result, err := h.providerGateway.ActivateSIM(r.Context(), &req)
	if err != nil {
		h.writeCanonicalErrorWith(w, r, "ActivateSIM", err, activationStatus)
		return
	}
	out, ok := mapper.MapSIMActivationAccepted(result)
	if !ok {
		h.writeCanonicalErrorWith(w, r, "ActivateSIM",
			pc.NewError(pc.ErrCodeUnmapped, "the gateway returned no activation result", "", ""), activationStatus)
		return
	}
	// 202: accepted, not done.
	respond(w, http.StatusAccepted, out)
}

// GetSIMActivationStatus godoc
// POST /v1/providers/provisioning/sims/activation-status
//
// What is known of one activation, by the Idempotency-Key it was sent with, and
// whether authoritative provider evidence confirms it. Read-only. POST so the
// ICCID travels in the body, never in a URL.
func (h *HTTPHandler) GetSIMActivationStatus(w http.ResponseWriter, r *http.Request) {
	if !h.providerGatewayReady(w, r) {
		return
	}
	var req pc.ActivationStatusRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxInvokeBody)).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	status, err := h.providerGateway.ActivationStatus(r.Context(), &req)
	if err != nil {
		h.writeCanonicalErrorWith(w, r, "GetSIMActivationStatus", err, activationStatus)
		return
	}
	respond(w, http.StatusOK, mapper.MapSIMActivationStatus(status))
}

// activationStatus: a provider refusal of an activation is 422 (nothing is
// being paid for), and an outcome that cannot be known is 409 — the caller must
// query the status, not repeat the write.
func activationStatus(code pc.ErrorCode) (int, bool) {
	switch code {
	case pc.ErrCodeOutcomeUnknown:
		return http.StatusConflict, true
	}
	return provisioningStatus(code)
}
