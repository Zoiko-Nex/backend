package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	dom "zoikonex/order-management-provisioning/internal/domain/custody"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	uccustody "zoikonex/order-management-provisioning/internal/usecase/custody"
)

// WithCustody attaches SIM custody recording.
func (h *HTTPHandler) WithCustody(uc *uccustody.Usecase) *HTTPHandler {
	h.custodyUC = uc
	return h
}

// RecordSIMCustody godoc
// POST /v1/sim-inventory/custody  (scope order:sim-inventory)
//
// Records physical custody changes from one stock count or intake. Each
// change stands alone: the answer lists which were applied and why any were
// refused.
func (h *HTTPHandler) RecordSIMCustody(w http.ResponseWriter, r *http.Request) {
	if h.custodyUC == nil {
		writeErrorReq(w, r, http.StatusServiceUnavailable, "CUSTODY_UNAVAILABLE", "SIM custody is not configured on this deployment.")
		return
	}
	var body struct {
		UploadReference string             `json:"upload_reference"`
		Changes         []uccustody.Change `json:"changes"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(&body); err != nil {
		writeErrorReq(w, r, http.StatusBadRequest, "INVALID_JSON", "Request body is not valid JSON for custody changes.")
		return
	}
	brand := GetBrandID(r.Context())
	if brand == "" || brand == "00000000-0000-0000-0000-000000000000" {
		writeErrorReq(w, r, http.StatusBadRequest, "BRAND_REQUIRED", "Custody belongs to one brand's stock; the token names no brand.")
		return
	}
	out, err := h.custodyUC.Record(r.Context(), GetTenantID(r.Context()), brand, body.UploadReference,
		pgstore.GetActorID(r.Context()), body.Changes)
	if errors.Is(err, dom.ErrUploadRefMissing) || errors.Is(err, dom.ErrTooManyChanges) {
		writeErrorReq(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
		return
	}
	if err != nil {
		writeErrorReq(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Custody changes could not be recorded.")
		return
	}
	applied := 0
	for _, o := range out {
		if o.Applied {
			applied++
		}
	}
	respondJSON(w, http.StatusOK, map[string]any{"applied": applied, "refused": len(out) - applied, "results": out})
}

// GetSIMCustodyHistory godoc
// GET /v1/sim-inventory/custody/{iccid}  (scope order:sim-inventory)
func (h *HTTPHandler) GetSIMCustodyHistory(w http.ResponseWriter, r *http.Request) {
	if h.custodyUC == nil {
		writeErrorReq(w, r, http.StatusServiceUnavailable, "CUSTODY_UNAVAILABLE", "SIM custody is not configured on this deployment.")
		return
	}
	events, err := h.custodyUC.History(r.Context(), GetTenantID(r.Context()), GetBrandID(r.Context()), r.PathValue("iccid"))
	if err != nil {
		writeErrorReq(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Custody history could not be read.")
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"data": events})
}
