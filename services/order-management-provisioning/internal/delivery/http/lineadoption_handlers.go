package http

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	"zoikonex/order-management-provisioning/internal/billing"
	"zoikonex/order-management-provisioning/internal/customeraccount"
	dom "zoikonex/order-management-provisioning/internal/domain/lineadoption"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	ucactivation "zoikonex/order-management-provisioning/internal/usecase/activation"
	uclineadoption "zoikonex/order-management-provisioning/internal/usecase/lineadoption"
)

// maxReportBody holds the largest report accepted.
const maxReportBody = 4 << 20

// WithLineAdoption attaches the recording of lines live before ZoikoNex (#193).
func (h *HTTPHandler) WithLineAdoption(uc *uclineadoption.Usecase) *HTTPHandler {
	h.lineAdoption = uc
	return h
}

// adoption runs fn for a caller that has a brand and names a real batch.
func (h *HTTPHandler) adoption(created int, fn func(r *http.Request, w uclineadoption.Who, id string) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		who := uclineadoption.Who{TenantID: GetTenantID(r.Context()), BrandID: GetBrandID(r.Context()), Actor: pgstore.GetActorID(r.Context())}
		id := r.PathValue("id")
		switch {
		case h.lineAdoption == nil:
			writeErrorReq(w, r, http.StatusServiceUnavailable, "NOT_CONFIGURED", "Recording existing lines is not configured on this deployment.")
			return
		case who.BrandID == "" || who.BrandID == uuid.Nil.String():
			writeErrorReq(w, r, http.StatusBadRequest, "BRAND_REQUIRED", "Choose a brand first.")
			return
		case id != "" && uuid.Validate(id) != nil:
			writeErrorReq(w, r, http.StatusNotFound, "NOT_FOUND", "not found")
			return
		}
		out, err := fn(r, who, id)
		if err != nil {
			adoptionError(w, r, err)
			return
		}
		respondJSON(w, created, out)
	}
}

func readBody(r *http.Request, max int64, dst any) error {
	if err := json.NewDecoder(io.LimitReader(r.Body, max)).Decode(dst); err != nil {
		return dom.Invalid("the body is not valid JSON")
	}
	return nil
}

// StageLineAdoption: POST /v1/line-adoptions
func (h *HTTPHandler) StageLineAdoption() http.HandlerFunc {
	return h.adoption(http.StatusCreated, func(r *http.Request, w uclineadoption.Who, _ string) (any, error) {
		var in uclineadoption.Report
		if err := readBody(r, maxReportBody, &in); err != nil {
			return nil, err
		}
		return h.lineAdoption.Stage(r.Context(), w, in)
	})
}

// ListLineAdoptions: GET /v1/line-adoptions
func (h *HTTPHandler) ListLineAdoptions() http.HandlerFunc {
	return h.adoption(http.StatusOK, func(r *http.Request, w uclineadoption.Who, _ string) (any, error) {
		list, err := h.lineAdoption.List(r.Context(), w)
		return map[string]any{"data": list}, err
	})
}

// GetLineAdoption: GET /v1/line-adoptions/{id}
func (h *HTTPHandler) GetLineAdoption() http.HandlerFunc {
	return h.adoption(http.StatusOK, func(r *http.Request, w uclineadoption.Who, id string) (any, error) {
		return h.lineAdoption.Get(r.Context(), w, id)
	})
}

// CheckLineAdoption: POST /v1/line-adoptions/{id}/check
func (h *HTTPHandler) CheckLineAdoption() http.HandlerFunc {
	return h.adoption(http.StatusOK, func(r *http.Request, w uclineadoption.Who, id string) (any, error) {
		var in struct {
			RowID string `json:"row_id"`
		}
		if err := readBody(r, 1<<10, &in); err != nil {
			return nil, err
		}
		return h.lineAdoption.Check(r.Context(), w, id, in.RowID)
	})
}

// SetLineAdoptionLines: POST /v1/line-adoptions/{id}/lines
func (h *HTTPHandler) SetLineAdoptionLines() http.HandlerFunc {
	return h.adoption(http.StatusOK, func(r *http.Request, w uclineadoption.Who, id string) (any, error) {
		var in uclineadoption.Set
		if err := readBody(r, 1<<20, &in); err != nil {
			return nil, err
		}
		return h.lineAdoption.SetLines(r.Context(), w, id, in)
	})
}

// DecideLineAdoption: POST /v1/line-adoptions/{id}/adopt, /reject, /undo
func (h *HTTPHandler) DecideLineAdoption(what string) http.HandlerFunc {
	return h.adoption(http.StatusOK, func(r *http.Request, w uclineadoption.Who, id string) (any, error) {
		var in struct {
			Version int    `json:"version"`
			Note    string `json:"note"`
		}
		if err := readBody(r, 16<<10, &in); err != nil {
			return nil, err
		}
		switch what {
		case "adopt":
			return h.lineAdoption.Adopt(r.Context(), w, id, in.Version, in.Note)
		case "undo":
			return h.lineAdoption.Undo(r.Context(), w, id, in.Version, in.Note)
		}
		return h.lineAdoption.Reject(r.Context(), w, id, in.Version, in.Note)
	})
}

func adoptionError(w http.ResponseWriter, r *http.Request, err error) {
	var refusal *ucactivation.GatewayError
	if errors.As(err, &refusal) {
		writeErrorReq(w, r, http.StatusBadGateway, "CARRIER_READ_REFUSED", "The carrier's record could not be read: "+refusal.Message)
		return
	}
	for _, m := range []struct {
		err    error
		status int
		code   string
	}{
		{dom.ErrNotFound, http.StatusNotFound, "NOT_FOUND"},
		{dom.ErrInvalid, http.StatusBadRequest, "INVALID_INPUT"},
		{dom.ErrStale, http.StatusConflict, "VERSION_CONFLICT"},
		{dom.ErrConflict, http.StatusConflict, "LINE_ADOPTION_NOT_POSSIBLE"},
		{dom.ErrUnavailable, http.StatusServiceUnavailable, "NOT_CONFIGURED"},
		{customeraccount.ErrNotOwned, http.StatusNotFound, "ACCOUNT_NOT_FOUND"},
		{customeraccount.ErrLookupUnavailable, http.StatusServiceUnavailable, "ACCOUNT_NOT_READ"},
		{billing.ErrUnavailable, http.StatusServiceUnavailable, "BILLING_NOT_READ"},
		{ucactivation.ErrGatewayUnavailable, http.StatusServiceUnavailable, "CARRIER_NOT_READ"},
		{evidenceclient.ErrUnavailable, http.StatusServiceUnavailable, "EVIDENCE_UNAVAILABLE"},
	} {
		if errors.Is(err, m.err) {
			writeErrorReq(w, r, m.status, m.code, err.Error())
			return
		}
	}
	slog.ErrorContext(r.Context(), "line adoption", "error", err.Error())
	writeErrorReq(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "The request could not be handled.")
}
