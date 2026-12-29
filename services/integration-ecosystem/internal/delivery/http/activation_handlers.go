package http

import (
	"encoding/json"
	"io"
	"net/http"

	"zoikonex/integration-ecosystem/internal/delivery/http/mapper"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	providergatewayUC "zoikonex/integration-ecosystem/internal/usecase/providergateway"
)

// ActivateSIM godoc
// POST /v1/providers/provisioning/sims/activate
//
// Canonical SIM activation (provisioning.sim.activate). Sent at most once per Idempotency-Key; the answer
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
	h.writeAccepted(w, r, "ActivateSIM", result, err)
}

// writeAccepted answers a provisioning write: 202, accepted and not done.
func (h *HTTPHandler) writeAccepted(w http.ResponseWriter, r *http.Request, name string, result *providergatewayUC.Result, err error) {
	if err != nil {
		h.writeCanonicalErrorWith(w, r, name, err, activationStatus)
		return
	}
	out, ok := mapper.MapSIMActivationAccepted(result)
	if !ok {
		h.writeCanonicalErrorWith(w, r, name,
			pc.NewError(pc.ErrCodeUnmapped, "the gateway returned no provisioning result", "", ""), activationStatus)
		return
	}
	respond(w, http.StatusAccepted, out)
}

// ChangeLine godoc
// POST /v1/providers/provisioning/subscribers/change
//
// Suspends, restores, terminates, or changes the SIM or plan of a line. Sent at
// most once per Idempotency-Key; the answer is acceptance only.
func (h *HTTPHandler) ChangeLine(w http.ResponseWriter, r *http.Request) {
	if !h.providerGatewayReady(w, r) {
		return
	}
	var req pc.LineChangeRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxInvokeBody)).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	if req.IdempotencyKey == "" {
		req.IdempotencyKey = r.Header.Get("Idempotency-Key")
	}
	result, err := h.providerGateway.ChangeLine(r.Context(), &req)
	h.writeAccepted(w, r, "ChangeLine", result, err)
}

// GetLineChangeStatus godoc
// POST /v1/providers/provisioning/subscribers/change-status
//
// What became of one change, by its key. Read-only.
func (h *HTTPHandler) GetLineChangeStatus(w http.ResponseWriter, r *http.Request) {
	if !h.providerGatewayReady(w, r) {
		return
	}
	var req pc.LineChangeStatusRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxInvokeBody)).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	status, err := h.providerGateway.LineChangeStatus(r.Context(), &req)
	if err != nil {
		h.writeCanonicalErrorWith(w, r, "GetLineChangeStatus", err, activationStatus)
		return
	}
	respond(w, http.StatusOK, mapper.MapSIMActivationStatus(status))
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
