package http

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	lp "zoikonex/customer-account/internal/domain/lineprotection"
	sc "zoikonex/customer-account/internal/domain/safeconnections"
	lpUC "zoikonex/customer-account/internal/usecase/lineprotection"
	scUC "zoikonex/customer-account/internal/usecase/safeconnections"
)

// Safe Connections line separation cases (47 CFR Part 64 Subpart II). Every
// route needs customer:safe-connections:manage. The record holds no names,
// contact details or documents (ZN-ADR-013): the checklist says whether each
// element of a complete request was provided.

func (h *HTTPHandler) scReady(w http.ResponseWriter) bool {
	if h.safeConnections == nil {
		h.respondError(w, http.StatusServiceUnavailable, "SAFE_CONNECTIONS_UNAVAILABLE", "Safe Connections cases are not set up on this server.")
		return false
	}
	return true
}

// OpenSafeConnectionsCase answers POST /v1/safe-connections-cases.
func (h *HTTPHandler) OpenSafeConnectionsCase(w http.ResponseWriter, r *http.Request) {
	if !h.scReady(w) {
		return
	}
	var req struct {
		AccountID  string       `json:"account_id"`
		Lines      []sc.Line    `json:"lines"`
		Checklist  sc.Checklist `json:"checklist"`
		AuthStatus string       `json:"auth_status"`
		AuthMethod string       `json:"auth_method"`
		ReceivedAt time.Time    `json:"received_at"`
	}
	if !decodeBody(w, r, &req) || (req.AccountID != "" && !uuidPattern.MatchString(req.AccountID)) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON with lines [{msisdn, role}] and the checklist; account_id, if given, a UUID.")
		return
	}
	for i := range req.Lines {
		req.Lines[i].ProtectionID = "" // found by the service, never taken from the caller
	}
	c, err := h.safeConnections.Open(r.Context(), scUC.OpenInput{TenantID: GetTenantID(r.Context()), AccountID: req.AccountID,
		Lines: req.Lines, Checklist: req.Checklist, AuthStatus: req.AuthStatus, AuthMethod: req.AuthMethod,
		ReceivedAt: req.ReceivedAt, Actor: actorOf(r.Context())})
	if err != nil {
		h.safeConnectionsError(w, err)
		return
	}
	h.respondJSON(w, http.StatusCreated, c)
}

// ListSafeConnectionsCases answers GET /v1/safe-connections-cases: open cases,
// the nearest deadline first, or with ?status=CLOSED the closed ones whose
// detail is still held.
func (h *HTTPHandler) ListSafeConnectionsCases(w http.ResponseWriter, r *http.Request) {
	if !h.scReady(w) {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
	read := h.safeConnections.ListOpen
	switch r.URL.Query().Get("status") {
	case "", "OPEN":
	case "CLOSED":
		read = h.safeConnections.ListClosed
	default:
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "status must be OPEN or CLOSED.")
		return
	}
	list, err := read(r.Context(), GetTenantID(r.Context()), limit)
	if err != nil {
		h.safeConnectionsError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"data": list})
}

// GetSafeConnectionsCase answers GET /v1/safe-connections-cases/{id}.
func (h *HTTPHandler) GetSafeConnectionsCase(w http.ResponseWriter, r *http.Request) {
	if !h.scReady(w) || !h.scID(w, r) {
		return
	}
	c, err := h.safeConnections.Get(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	if err != nil {
		h.safeConnectionsError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, c)
}

// UpdateSafeConnectionsCase answers PATCH /v1/safe-connections-cases/{id}:
// the checklist and the authentication result of an open case.
func (h *HTTPHandler) UpdateSafeConnectionsCase(w http.ResponseWriter, r *http.Request) {
	if !h.scReady(w) || !h.scID(w, r) {
		return
	}
	var req struct {
		Version     int             `json:"version"`
		Checklist   *sc.Checklist   `json:"checklist"`
		AuthStatus  *string         `json:"auth_status"`
		AuthMethod  *string         `json:"auth_method"`
		LineChanges []sc.LineChange `json:"line_changes"`
	}
	if !decodeBody(w, r, &req) || req.Version <= 0 {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON with version and any of checklist, auth_status, auth_method, line_changes.")
		return
	}
	c, err := h.safeConnections.Update(r.Context(), scUC.UpdateInput{TenantID: GetTenantID(r.Context()), CaseID: r.PathValue("id"),
		Version: req.Version, Checklist: req.Checklist, AuthStatus: req.AuthStatus, AuthMethod: req.AuthMethod,
		LineChanges: req.LineChanges, Actor: actorOf(r.Context())})
	if err != nil {
		h.safeConnectionsError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, c)
}

// RecordSafeConnectionsNotice answers POST /v1/safe-connections-cases/{id}/notices.
func (h *HTTPHandler) RecordSafeConnectionsNotice(w http.ResponseWriter, r *http.Request) {
	if !h.scReady(w) || !h.scID(w, r) {
		return
	}
	var req struct {
		Version int       `json:"version"`
		Kind    string    `json:"kind"`
		SentAt  time.Time `json:"sent_at"`
	}
	if !decodeBody(w, r, &req) || req.Version <= 0 {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON with version and kind (SUBMISSION, OUTCOME or FORMAL_NOTICE_DATE).")
		return
	}
	c, err := h.safeConnections.RecordNotice(r.Context(), scUC.NoticeInput{TenantID: GetTenantID(r.Context()), CaseID: r.PathValue("id"),
		Version: req.Version, Kind: req.Kind, SentAt: req.SentAt, Actor: actorOf(r.Context())})
	if err != nil {
		h.safeConnectionsError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, c)
}

// CloseSafeConnectionsCase answers POST /v1/safe-connections-cases/{id}/close.
func (h *HTTPHandler) CloseSafeConnectionsCase(w http.ResponseWriter, r *http.Request) {
	if !h.scReady(w) || !h.scID(w, r) {
		return
	}
	var req struct {
		Version             int    `json:"version"`
		Outcome             string `json:"outcome"`
		Reason              string `json:"reason"`
		AlternativesOffered bool   `json:"alternatives_offered"`
	}
	if !decodeBody(w, r, &req) || req.Version <= 0 {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON with version, outcome and, for NOT_FEASIBLE or REJECTED, reason and alternatives_offered.")
		return
	}
	c, err := h.safeConnections.Close(r.Context(), scUC.CloseInput{TenantID: GetTenantID(r.Context()), CaseID: r.PathValue("id"),
		Version: req.Version, Outcome: req.Outcome, Reason: req.Reason, AlternativesOffered: req.AlternativesOffered, Actor: actorOf(r.Context())})
	if err != nil {
		h.safeConnectionsError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, c)
}

// RetainSafeConnectionsCase answers POST /v1/safe-connections-cases/{id}/retention:
// keep the record beyond 90 days for a law enforcement request.
func (h *HTTPHandler) RetainSafeConnectionsCase(w http.ResponseWriter, r *http.Request) {
	h.scRetention(w, r, false)
}

// EndSafeConnectionsRetention answers POST /v1/safe-connections-cases/{id}/retention/end.
func (h *HTTPHandler) EndSafeConnectionsRetention(w http.ResponseWriter, r *http.Request) {
	h.scRetention(w, r, true)
}

func (h *HTTPHandler) scRetention(w http.ResponseWriter, r *http.Request, end bool) {
	if !h.scReady(w) || !h.scID(w, r) {
		return
	}
	var req struct {
		Version     int       `json:"version"`
		RequestRef  string    `json:"request_ref"`
		RetainUntil time.Time `json:"retain_until"`
	}
	if !decodeBody(w, r, &req) || req.Version <= 0 {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Body must be JSON with version and, to keep a record, request_ref and retain_until.")
		return
	}
	c, err := h.safeConnections.Retain(r.Context(), scUC.RetainInput{TenantID: GetTenantID(r.Context()), CaseID: r.PathValue("id"),
		Version: req.Version, End: end, RequestRef: req.RequestRef, Until: req.RetainUntil, Actor: actorOf(r.Context())})
	if err != nil {
		h.safeConnectionsError(w, err)
		return
	}
	h.respondJSON(w, http.StatusOK, c)
}

func (h *HTTPHandler) scID(w http.ResponseWriter, r *http.Request) bool {
	if !uuidPattern.MatchString(r.PathValue("id")) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "The case id must be a UUID.")
		return false
	}
	return true
}

func (h *HTTPHandler) safeConnectionsError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sc.ErrInvalidCase), errors.Is(err, sc.ErrInvalidField), errors.Is(err, sc.ErrInvalidReceivedAt), errors.Is(err, sc.ErrInvalidLineChange),
		errors.Is(err, sc.ErrInvalidNotice), errors.Is(err, sc.ErrInvalidRetention), errors.Is(err, lp.ErrInvalidMSISDN):
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, sc.ErrNotFound):
		h.respondError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, sc.ErrClosed), errors.Is(err, sc.ErrCannotClose), errors.Is(err, sc.ErrVersionConflict), errors.Is(err, sc.ErrNotRetained):
		h.respondError(w, http.StatusConflict, "CONFLICT", err.Error())
	case errors.Is(err, scUC.ErrEvidenceUnavailable), errors.Is(err, lpUC.ErrEvidenceUnavailable):
		h.logger.Error("safe connections change not recorded in the evidence ledger", "error", err.Error())
		h.respondError(w, http.StatusServiceUnavailable, "EVIDENCE_UNAVAILABLE", "The change could not be recorded in the evidence ledger, so it was not made.")
	default:
		h.logger.Error("safe connections request failed", "error", err.Error())
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "The request could not be completed.")
	}
}
