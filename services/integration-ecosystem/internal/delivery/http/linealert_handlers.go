package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	dom "zoikonex/integration-ecosystem/internal/domain/linealert"
	linealertUC "zoikonex/integration-ecosystem/internal/usecase/linealert"
)

// SetLineAlerts wires the port-out and SIM-change customer alerts (D08, #196).
func (h *HTTPHandler) SetLineAlerts(uc *linealertUC.Settings) { h.lineAlerts = uc }

func (h *HTTPHandler) lineAlertsReady(w http.ResponseWriter, r *http.Request) bool {
	if h.lineAlerts == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "LINE_ALERTS_UNAVAILABLE", "Line alerts are not configured on this deployment.")
		return false
	}
	return true
}

// ownConnector answers 404 unless the caller's tenant owns the connector.
func (h *HTTPHandler) ownConnector(w http.ResponseWriter, r *http.Request) bool {
	c, err := h.connectorUsecase.GetConnector(r.Context(), r.PathValue("id"))
	if err != nil || c == nil {
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "Connector not found.")
		return false
	}
	return true
}

// GetLineAlertSettings godoc
// GET /v1/connectors/{id}/line-alert-settings
func (h *HTTPHandler) GetLineAlertSettings(w http.ResponseWriter, r *http.Request) {
	if !h.lineAlertsReady(w, r) || !h.ownConnector(w, r) {
		return
	}
	s, err := h.lineAlerts.Get(r.Context(), r.PathValue("id"))
	if errors.Is(err, dom.ErrNoSettings) {
		respondHTTPError(w, r, http.StatusNotFound, "LINE_ALERT_SETTINGS_NOT_FOUND",
			"This connector has no line alert settings, so port-out and SIM-change alerts cannot be sent.")
		return
	}
	if err != nil {
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Line alert settings could not be read.")
		return
	}
	respond(w, http.StatusOK, s)
}

// PutLineAlertSettings godoc
// PUT /v1/connectors/{id}/line-alert-settings  (scope integration:connector:write)
//
// Body: service_grade, language, port_out_message, sim_change_message (each
// message must contain {last4}), and version (0 to create, else the current).
func (h *HTTPHandler) PutLineAlertSettings(w http.ResponseWriter, r *http.Request) {
	if !h.lineAlertsReady(w, r) || !h.ownConnector(w, r) {
		return
	}
	var s dom.Settings
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&s); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	s.ConnectorID = r.PathValue("id")
	respondSettingsPut(w, r, h.lineAlerts.Put(r.Context(), &s, ActorFromContext(r.Context())), s)
}

// GetLineAlertEmailSettings godoc
// GET /v1/connectors/{id}/line-alert-email-settings
func (h *HTTPHandler) GetLineAlertEmailSettings(w http.ResponseWriter, r *http.Request) {
	if !h.lineAlertsReady(w, r) || !h.ownConnector(w, r) {
		return
	}
	s, err := h.lineAlerts.GetEmail(r.Context(), r.PathValue("id"))
	if errors.Is(err, dom.ErrNoEmailSettings) {
		respondHTTPError(w, r, http.StatusNotFound, "LINE_ALERT_EMAIL_SETTINGS_NOT_FOUND",
			"This connector has no email fallback text, so an undelivered SMS alert is not followed by an email.")
		return
	}
	if err != nil {
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Line alert email settings could not be read.")
		return
	}
	respond(w, http.StatusOK, s)
}

// PutLineAlertEmailSettings godoc
// PUT /v1/connectors/{id}/line-alert-email-settings  (scope integration:connector:write)
//
// Body: port_out_subject, port_out_body, sim_change_subject, sim_change_body
// (each body must contain {last4}), and version (0 to create, else the current).
func (h *HTTPHandler) PutLineAlertEmailSettings(w http.ResponseWriter, r *http.Request) {
	if !h.lineAlertsReady(w, r) || !h.ownConnector(w, r) {
		return
	}
	var s dom.EmailSettings
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&s); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	s.ConnectorID = r.PathValue("id")
	respondSettingsPut(w, r, h.lineAlerts.PutEmail(r.Context(), &s, ActorFromContext(r.Context())), s)
}

// respondSettingsPut answers a settings PUT with the stored settings or the
// error.
func respondSettingsPut(w http.ResponseWriter, r *http.Request, err error, stored any) {
	switch {
	case errors.Is(err, dom.ErrInvalidSettings):
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", strings.ReplaceAll(err.Error(), "\n", ": "))
	case errors.Is(err, dom.ErrSettingsConflict):
		respondHTTPError(w, r, http.StatusConflict, "VERSION_CONFLICT", err.Error())
	case err != nil:
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Line alert settings could not be stored.")
	default:
		respond(w, http.StatusOK, stored)
	}
}

// lineAlertView is an alert as shown: the line by its last four digits only.
type lineAlertView struct {
	AlertID      string     `json:"alert_id"`
	ConnectorID  string     `json:"connector_id"`
	RequestType  string     `json:"request_type"`
	Decision     string     `json:"decision,omitempty"`
	MSISDNLast4  string     `json:"msisdn_last4"`
	Status       string     `json:"status"`
	InvocationID string     `json:"invocation_id,omitempty"`
	Detail       string     `json:"detail,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	SentAt       *time.Time `json:"sent_at,omitempty"`
	// Email fallback: status and detail (address masked).
	FallbackStatus string     `json:"fallback_status,omitempty"`
	FallbackDetail string     `json:"fallback_detail,omitempty"`
	FallbackAt     *time.Time `json:"fallback_at,omitempty"`
}

// ListLineAlerts godoc
// GET /v1/line-alerts?connector_id=&limit=
func (h *HTTPHandler) ListLineAlerts(w http.ResponseWriter, r *http.Request) {
	if !h.lineAlertsReady(w, r) {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.lineAlerts.List(r.Context(), r.URL.Query().Get("connector_id"), limit)
	if err != nil {
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Line alerts could not be read.")
		return
	}
	out := make([]lineAlertView, 0, len(list))
	for _, a := range list {
		out = append(out, lineAlertView{AlertID: a.AlertID, ConnectorID: a.ConnectorID, RequestType: a.RequestType,
			Decision: a.Decision, MSISDNLast4: a.MSISDNLast4, Status: a.Status, InvocationID: a.InvocationID,
			Detail: a.Detail, CreatedAt: a.CreatedAt, SentAt: a.SentAt,
			FallbackStatus: a.FallbackStatus, FallbackDetail: a.FallbackDetail, FallbackAt: a.FallbackAt})
	}
	respond(w, http.StatusOK, map[string]any{"data": out})
}
