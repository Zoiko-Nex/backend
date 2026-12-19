package http

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	dom "zoikonex/integration-ecosystem/internal/domain/manualchange"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	manualchangeUC "zoikonex/integration-ecosystem/internal/usecase/manualchange"
)

// SetManualChanges attaches manual provider-portal change recording.
func (h *HTTPHandler) SetManualChanges(uc *manualchangeUC.Usecase) { h.manualChanges = uc }

func (h *HTTPHandler) manualChangesReady(w http.ResponseWriter, r *http.Request) bool {
	if h.manualChanges == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MANUAL_CHANGES_UNAVAILABLE", "Manual change recording needs the provider gateway; it is not configured.")
		return false
	}
	return true
}

// RecordManualChange godoc
// POST /v1/connectors/{id}/manual-changes  (scope integration:manual-change:write)
//
// Records a change made directly in the provider's portal under an approved
// incident or operational exception. Automated writes to the line are refused
// until it is reconciled.
func (h *HTTPHandler) RecordManualChange(w http.ResponseWriter, r *http.Request) {
	if !h.manualChangesReady(w, r) {
		return
	}
	var body struct {
		MSISDN            string    `json:"msisdn"`
		ICCID             string    `json:"iccid"`
		Operation         string    `json:"operation"`
		IncidentReference string    `json:"incident_reference"`
		Reason            string    `json:"reason"`
		PerformedBy       string    `json:"performed_by"`
		PerformedAt       time.Time `json:"performed_at"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&body); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	c, err := h.manualChanges.Record(r.Context(), manualchangeUC.RecordInput{
		ConnectorID: r.PathValue("id"), Line: manualchangeUC.Line{MSISDN: body.MSISDN, ICCID: body.ICCID},
		Operation: body.Operation, IncidentReference: body.IncidentReference, Reason: body.Reason,
		PerformedBy: body.PerformedBy, PerformedAt: body.PerformedAt, Actor: ActorFromContext(r.Context()),
	})
	if err != nil {
		h.manualChangeError(w, r, err)
		return
	}
	respond(w, http.StatusCreated, c)
}

// ListManualChanges godoc
// GET /v1/manual-changes?status=OPEN|RECONCILED&limit=
func (h *HTTPHandler) ListManualChanges(w http.ResponseWriter, r *http.Request) {
	if !h.manualChangesReady(w, r) {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.manualChanges.List(r.Context(), postgres.GetTenantID(r.Context()), r.URL.Query().Get("status"), limit)
	if err != nil {
		h.manualChangeError(w, r, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"data": list})
}

// ReconcileManualChange godoc
// POST /v1/manual-changes/{id}/reconcile  (scope integration:manual-change:write)
//
// Re-reads the line from the provider and closes the change. The line is
// given again ({msisdn, iccid}) because only its hash is kept.
func (h *HTTPHandler) ReconcileManualChange(w http.ResponseWriter, r *http.Request) {
	if !h.manualChangesReady(w, r) {
		return
	}
	var line manualchangeUC.Line
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&line); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON with the line's msisdn and/or iccid.")
		return
	}
	c, err := h.manualChanges.Reconcile(r.Context(), postgres.GetTenantID(r.Context()), r.PathValue("id"), line,
		ActorFromContext(r.Context()))
	if err != nil {
		h.manualChangeError(w, r, err)
		return
	}
	respond(w, http.StatusOK, c)
}

func (h *HTTPHandler) manualChangeError(w http.ResponseWriter, r *http.Request, err error) {
	var ce *pc.Error
	switch {
	case errors.Is(err, dom.ErrInvalid), errors.Is(err, dom.ErrBadOperation), errors.Is(err, dom.ErrFutureChange),
		errors.Is(err, guardrail.ErrInvalidReference):
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, dom.ErrNotFound), errors.Is(err, dom.ErrNotConnector):
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, dom.ErrNotOpen), errors.Is(err, dom.ErrLineMismatch):
		respondHTTPError(w, r, http.StatusConflict, "CONFLICT", err.Error())
	case errors.Is(err, dom.ErrStateUnknown):
		respondHTTPError(w, r, http.StatusConflict, "PROVIDER_STATE_UNKNOWN", err.Error())
	case errors.Is(err, guardrail.ErrNoHasher):
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED", err.Error())
	case errors.As(err, &ce):
		h.writeCanonicalErrorWith(w, r, "ReconcileManualChange", err, provisioningStatus)
	default:
		h.logger.ErrorContext(r.Context(), "manual change failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "The manual change could not be processed.")
	}
}
