package http

import (
	"encoding/json"
	"io"
	"net/http"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	providergatewayUC "zoikonex/integration-ecosystem/internal/usecase/providergateway"
)

// Canonical FIXED_BROADBAND reads (issue #69).
//
// Only the two reads with no side effect are routed: address search and line
// availability. Nothing else on the broadband port has a route:
//
//   - appointment search: the supplier has not confirmed it holds no slot;
//   - offering qualification: refused by the gateway (side effect unconfirmed);
//   - address registration, appointment booking, order submission: writes,
//     which this deployment does not enable.
//
// The tenant and brand reach the gateway only through the request context the
// auth middleware set. The request types carry no tenant or brand field, so a
// body cannot name one.
//
// Requests and responses carry postal addresses and Openreach NAD/UPRN keys.
// Nothing here logs a body.

// broadbandGateway returns the broadband port of the configured gateway, or
// writes 503 and returns false.
func (h *HTTPHandler) broadbandGateway(w http.ResponseWriter, r *http.Request) (providergatewayUC.Broadband, bool) {
	if !h.providerGatewayReady(w, r) {
		return nil, false
	}
	b, ok := providergatewayUC.AsBroadband(h.providerGateway)
	if !ok {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "GATEWAY_NOT_CONFIGURED",
			"The canonical provider gateway on this deployment does not serve fixed broadband.")
		return nil, false
	}
	return b, true
}

// SearchBroadbandAddresses godoc
// POST /v1/providers/broadband/addresses/search
//
// Canonical broadband.address.search: Openreach premises for a postcode.
// Read-only; no Idempotency-Key. POST so the postcode is never in a URL.
func (h *HTTPHandler) SearchBroadbandAddresses(w http.ResponseWriter, r *http.Request) {
	gw, ok := h.broadbandGateway(w, r)
	if !ok {
		return
	}
	var req pc.AddressSearchRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxInvokeBody)).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	result, err := gw.SearchAddresses(r.Context(), &req)
	if err != nil {
		h.writeCanonicalErrorWith(w, r, "SearchBroadbandAddresses", err, broadbandStatus)
		return
	}
	// A nil result, a response of another type and a nil response are all a
	// gateway defect: UNMAPPED, never a panic or a pass-through.
	var resp *pc.AddressSearchResponse
	if result != nil {
		resp, _ = result.Response.(*pc.AddressSearchResponse)
	}
	if resp == nil {
		h.writeCanonicalErrorWith(w, r, "SearchBroadbandAddresses",
			pc.NewError(pc.ErrCodeUnmapped, "the gateway returned no address search response", "", ""), broadbandStatus)
		return
	}
	out := *resp
	if out.Candidates == nil {
		out.Candidates = []pc.AddressCandidate{}
	}
	shaped := *result
	shaped.Response = &out
	respond(w, http.StatusOK, &shaped)
}

// CheckBroadbandLineAvailability godoc
// POST /v1/providers/broadband/lines/availability
//
// Canonical broadband.line.availability: which access technologies a premises,
// identified by its Openreach NAD and district, can take. Read-only; no
// Idempotency-Key.
func (h *HTTPHandler) CheckBroadbandLineAvailability(w http.ResponseWriter, r *http.Request) {
	gw, ok := h.broadbandGateway(w, r)
	if !ok {
		return
	}
	var req pc.LineAvailabilityRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxInvokeBody)).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	result, err := gw.CheckLineAvailability(r.Context(), &req)
	if err != nil {
		h.writeCanonicalErrorWith(w, r, "CheckBroadbandLineAvailability", err, broadbandStatus)
		return
	}
	// A nil result, a response of another type and a nil response are all a
	// gateway defect: UNMAPPED, never a panic or a pass-through.
	var resp *pc.LineAvailabilityResponse
	if result != nil {
		resp, _ = result.Response.(*pc.LineAvailabilityResponse)
	}
	if resp == nil {
		h.writeCanonicalErrorWith(w, r, "CheckBroadbandLineAvailability",
			pc.NewError(pc.ErrCodeUnmapped, "the gateway returned no line availability response", "", ""), broadbandStatus)
		return
	}
	out := *resp
	if out.Technologies == nil {
		out.Technologies = []pc.TechnologyAvailability{}
	}
	shaped := *result
	shaped.Response = &out
	respond(w, http.StatusOK, &shaped)
}

// broadbandStatus adds one override to the canonical defaults for the
// broadband reads: a premises or reference the supplier does not hold is 404,
// not 502.
func broadbandStatus(code pc.ErrorCode) (int, bool) {
	if code == pc.ErrCodeNotFound {
		return http.StatusNotFound, true
	}
	return 0, false
}
