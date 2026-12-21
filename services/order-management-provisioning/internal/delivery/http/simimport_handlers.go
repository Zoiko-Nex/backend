package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	dom "zoikonex/order-management-provisioning/internal/domain/simimport"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	ucsimimport "zoikonex/order-management-provisioning/internal/usecase/simimport"
)

// WithSIMImports attaches SIM import batches (#192).
func (h *HTTPHandler) WithSIMImports(uc *ucsimimport.Usecase) *HTTPHandler {
	h.simImportUC = uc
	return h
}

func (h *HTTPHandler) simImportsReady(w http.ResponseWriter, r *http.Request) bool {
	if h.simImportUC == nil {
		writeErrorReq(w, r, http.StatusServiceUnavailable, "SIM_IMPORT_UNAVAILABLE", "SIM import batches are not configured on this deployment.")
		return false
	}
	return true
}

// StageSIMImportBatch godoc
// POST /v1/sim-inventory/batches  (scope order:sim-inventory)
//
// Stages a carrier export: every row gets ACCEPTED, QUARANTINED (with a
// reason) or DUPLICATE, and the control totals are stored. Nothing enters
// stock until the batch is approved.
func (h *HTTPHandler) StageSIMImportBatch(w http.ResponseWriter, r *http.Request) {
	if !h.simImportsReady(w, r) {
		return
	}
	var body struct {
		BatchReference   string          `json:"batch_reference"`
		SourceAccount    string          `json:"source_account"`
		SourceFileName   string          `json:"source_file_name"`
		SourceFileSHA256 string          `json:"source_file_sha256"`
		SnapshotAt       time.Time       `json:"snapshot_at"`
		JurisdictionCode string          `json:"jurisdiction_code,omitempty"`
		Rows             []dom.SourceRow `json:"rows"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(&body); err != nil {
		writeErrorReq(w, r, http.StatusBadRequest, "INVALID_JSON", "Request body is not valid JSON for a SIM import batch.")
		return
	}
	b, replay, err := h.simImportUC.Stage(r.Context(), ucsimimport.StageInput{
		TenantID: GetTenantID(r.Context()), BrandID: GetBrandID(r.Context()), BatchReference: body.BatchReference,
		SourceAccount: body.SourceAccount, SourceFileName: body.SourceFileName, SourceFileSHA256: body.SourceFileSHA256,
		SnapshotAt: body.SnapshotAt, JurisdictionCode: body.JurisdictionCode, Rows: body.Rows,
		Actor: pgstore.GetActorID(r.Context()),
	})
	if err != nil {
		h.simImportError(w, r, err)
		return
	}
	code := http.StatusCreated
	if replay {
		code = http.StatusOK
	}
	respondJSON(w, code, b)
}

// ListSIMImportBatches godoc
// GET /v1/sim-inventory/batches?page_size=  (scope order:sim-inventory)
func (h *HTTPHandler) ListSIMImportBatches(w http.ResponseWriter, r *http.Request) {
	if !h.simImportsReady(w, r) {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
	list, err := h.simImportUC.List(r.Context(), GetTenantID(r.Context()), GetBrandID(r.Context()), limit)
	if err != nil {
		h.simImportError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"data": list})
}

// GetSIMImportBatch godoc
// GET /v1/sim-inventory/batches/{id}  (scope order:sim-inventory)
func (h *HTTPHandler) GetSIMImportBatch(w http.ResponseWriter, r *http.Request) {
	if !h.simImportsReady(w, r) {
		return
	}
	b, err := h.simImportUC.Get(r.Context(), GetTenantID(r.Context()), GetBrandID(r.Context()), r.PathValue("id"))
	if err != nil {
		h.simImportError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, b)
}

// ListSIMImportRows godoc
// GET /v1/sim-inventory/batches/{id}/rows?outcome=&page_size=&offset=  (scope order:sim-inventory)
func (h *HTTPHandler) ListSIMImportRows(w http.ResponseWriter, r *http.Request) {
	if !h.simImportsReady(w, r) {
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("page_size"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	rows, err := h.simImportUC.Rows(r.Context(), GetTenantID(r.Context()), GetBrandID(r.Context()), r.PathValue("id"), q.Get("outcome"), limit, offset)
	if err != nil {
		h.simImportError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"data": rows})
}

type simImportDecision struct {
	Version int    `json:"version"`
	Note    string `json:"note"`
}

func decodeDecision(w http.ResponseWriter, r *http.Request) (simImportDecision, bool) {
	var d simImportDecision
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&d); err != nil || d.Version <= 0 {
		writeErrorReq(w, r, http.StatusBadRequest, "INVALID_JSON", "Body must be JSON with the version you read and a note.")
		return d, false
	}
	return d, true
}

// ApproveSIMImportBatch godoc
// POST /v1/sim-inventory/batches/{id}/approve  (scope order:sim-inventory)
//
// Publishes the ACCEPTED rows through the SIM import: they arrive UNVERIFIED
// and are reserved only once verified against the carrier.
func (h *HTTPHandler) ApproveSIMImportBatch(w http.ResponseWriter, r *http.Request) {
	if !h.simImportsReady(w, r) {
		return
	}
	d, ok := decodeDecision(w, r)
	if !ok {
		return
	}
	b, err := h.simImportUC.Approve(r.Context(), GetTenantID(r.Context()), GetBrandID(r.Context()), r.PathValue("id"), d.Version, d.Note, pgstore.GetActorID(r.Context()))
	if err != nil {
		h.simImportError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, b)
}

// RejectSIMImportBatch godoc
// POST /v1/sim-inventory/batches/{id}/reject  (scope order:sim-inventory)
func (h *HTTPHandler) RejectSIMImportBatch(w http.ResponseWriter, r *http.Request) {
	if !h.simImportsReady(w, r) {
		return
	}
	d, ok := decodeDecision(w, r)
	if !ok {
		return
	}
	b, err := h.simImportUC.Reject(r.Context(), GetTenantID(r.Context()), GetBrandID(r.Context()), r.PathValue("id"), d.Version, d.Note, pgstore.GetActorID(r.Context()))
	if err != nil {
		h.simImportError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, b)
}

func (h *HTTPHandler) simImportError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, dom.ErrInvalidBatch), errors.Is(err, dom.ErrNoteRequired), errors.Is(err, dom.ErrInvalidOutcome):
		writeErrorReq(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, dom.ErrBrandRequired):
		writeErrorReq(w, r, http.StatusBadRequest, "BRAND_REQUIRED", err.Error())
	case errors.Is(err, dom.ErrNotFound):
		writeErrorReq(w, r, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, dom.ErrReferenceConflict), errors.Is(err, dom.ErrNotStaged), errors.Is(err, dom.ErrVersionConflict):
		writeErrorReq(w, r, http.StatusConflict, "CONFLICT", err.Error())
	default:
		// Publishing goes through the SIM import, whose own errors keep their
		// meaning.
		h.respondActivationError(w, r, err)
	}
}
