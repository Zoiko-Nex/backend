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
	brand, ok := custodyBrand(w, r)
	if !ok {
		return
	}
	out, err := h.custodyUC.Record(r.Context(), GetTenantID(r.Context()), brand, body.UploadReference,
		pgstore.GetActorID(r.Context()), body.Changes)
	if errors.Is(err, dom.ErrBrandRequired) {
		writeBrandRequired(w, r)
		return
	}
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
//
// Reads only the token's brand: another brand's SIM answers an empty list, the
// same as an ICCID nobody holds. Spaces and dashes in the ICCID are ignored.
func (h *HTTPHandler) GetSIMCustodyHistory(w http.ResponseWriter, r *http.Request) {
	if h.custodyUC == nil {
		writeErrorReq(w, r, http.StatusServiceUnavailable, "CUSTODY_UNAVAILABLE", "SIM custody is not configured on this deployment.")
		return
	}
	brand, ok := custodyBrand(w, r)
	if !ok {
		return
	}
	events, err := h.custodyUC.History(r.Context(), GetTenantID(r.Context()), brand, r.PathValue("iccid"))
	if errors.Is(err, dom.ErrBrandRequired) {
		writeBrandRequired(w, r)
		return
	}
	if err != nil {
		writeErrorReq(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Custody history could not be read.")
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"data": events})
}

// custodyBrand returns the request's brand, or answers 400 BRAND_REQUIRED when
// the credential names none (missing, nil UUID or not a UUID).
func custodyBrand(w http.ResponseWriter, r *http.Request) (string, bool) {
	brand := GetBrandID(r.Context())
	if !dom.ValidBrand(brand) {
		writeBrandRequired(w, r)
		return "", false
	}
	return brand, true
}

func writeBrandRequired(w http.ResponseWriter, r *http.Request) {
	writeErrorReq(w, r, http.StatusBadRequest, "BRAND_REQUIRED", "Custody belongs to one brand's stock; the token names no brand.")
}
