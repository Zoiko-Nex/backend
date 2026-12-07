package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	domincident "zoikonex/integration-ecosystem/internal/domain/incident"
	domrecon "zoikonex/integration-ecosystem/internal/domain/reconciliation"
	pgstore "zoikonex/integration-ecosystem/internal/repository/postgres"
)

// listLimit reads ?limit=, defaulting to 100 and capped at 500.
func listLimit(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || n <= 0 {
		return 100
	}
	return min(n, 500)
}

// ListIncidents returns the tenant's integration incidents: connector alerts
// (RUNBOOK §8.6) and reconciliation escalations. ?status= filters.
func (h *HTTPHandler) ListIncidents(w http.ResponseWriter, r *http.Request) {
	items, err := h.extRepo.ListIncidents(r.Context(), GetTenantID(r.Context()),
		r.URL.Query().Get("status"), listLimit(r))
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListIncidents failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list incidents.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"incidents": items})
}

// ListReconciliationExceptions returns the tenant's reconciliation breaks,
// most material and oldest first. ?status= and ?materiality= filter.
func (h *HTTPHandler) ListReconciliationExceptions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	items, err := h.extRepo.ListReconciliationExceptions(r.Context(), GetTenantID(r.Context()),
		q.Get("status"), q.Get("materiality"), listLimit(r))
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListReconciliationExceptions failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list reconciliation exceptions.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"exceptions": items})
}

// TransitionReconciliationException takes an exception for investigation or
// resolves it. Body: {"status": "INVESTIGATING"} or
// {"status": "RESOLVED", "resolution_note": "..."}. The actor comes from the
// token, never the body.
func (h *HTTPHandler) TransitionReconciliationException(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := uuid.Parse(id); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "exception id must be a UUID")
		return
	}
	var req struct {
		Status         string `json:"status"`
		ResolutionNote string `json:"resolution_note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "invalid request body")
		return
	}
	e, err := h.extRepo.TransitionReconciliationException(r.Context(), GetTenantID(r.Context()),
		id, req.Status, ActorFromContext(r.Context()), req.ResolutionNote)
	switch {
	case err == nil:
		respond(w, http.StatusOK, e)
	case errors.Is(err, pgstore.ErrExceptionNotFound):
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, domrecon.ErrResolutionNote):
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, domrecon.ErrExceptionTransition):
		respondHTTPError(w, r, http.StatusConflict, "INVALID_TRANSITION",
			"only OPEN -> INVESTIGATING and OPEN/INVESTIGATING -> RESOLVED are allowed; a write-off needs a second identity")
	case errors.Is(err, pgstore.ErrExceptionChanged):
		respondHTTPError(w, r, http.StatusConflict, "CONCURRENT_UPDATE", err.Error())
	default:
		h.logger.ErrorContext(r.Context(), "TransitionReconciliationException failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to update the exception.")
	}
}

// TransitionIncident moves an incident on. Body: {"status": "INVESTIGATING"},
// {"status": "RESOLVED", "resolution_note": "..."} or {"status": "CLOSED"}.
// Resolving is what lets the same condition raise a new incident. The actor
// comes from the token, never the body.
func (h *HTTPHandler) TransitionIncident(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := uuid.Parse(id); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "incident id must be a UUID")
		return
	}
	var req struct {
		Status         string `json:"status"`
		ResolutionNote string `json:"resolution_note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "invalid request body")
		return
	}
	inc, err := h.extRepo.TransitionIncident(r.Context(), GetTenantID(r.Context()),
		id, req.Status, ActorFromContext(r.Context()), req.ResolutionNote)
	switch {
	case err == nil:
		respond(w, http.StatusOK, inc)
	case errors.Is(err, pgstore.ErrIncidentNotFound):
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, domincident.ErrResolutionNote):
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, domincident.ErrTransition):
		respondHTTPError(w, r, http.StatusConflict, "INVALID_TRANSITION",
			"only OPEN -> INVESTIGATING, OPEN/INVESTIGATING -> RESOLVED (with a note) and RESOLVED -> CLOSED are allowed")
	case errors.Is(err, pgstore.ErrIncidentChanged):
		respondHTTPError(w, r, http.StatusConflict, "CONCURRENT_UPDATE", err.Error())
	default:
		h.logger.ErrorContext(r.Context(), "TransitionIncident failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to update the incident.")
	}
}
