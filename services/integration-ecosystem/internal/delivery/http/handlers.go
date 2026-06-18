package http

import (
	"encoding/json"
	"log/slog"
	"net/http"

	connectorUC "zoikonex/integration-ecosystem/internal/usecase/connector"
	dlqUC "zoikonex/integration-ecosystem/internal/usecase/dlq"
)

// HTTPHandler holds all usecase dependencies for the HTTP delivery layer.
type HTTPHandler struct {
	logger           *slog.Logger
	connectorUsecase connectorUC.ConnectorUsecase
	dlqUsecase       dlqUC.DLQUsecase
}

func NewHTTPHandler(
	logger *slog.Logger,
	connectorUsecase connectorUC.ConnectorUsecase,
	dlqUsecase dlqUC.DLQUsecase,
) *HTTPHandler {
	return &HTTPHandler{
		logger:           logger,
		connectorUsecase: connectorUsecase,
		dlqUsecase:       dlqUsecase,
	}
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

func respond(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func respondHTTPError(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	respondError(w, r, status, code, msg)
}

// ─── Health ───────────────────────────────────────────────────────────────────

// Health godoc
// GET /health
func (h *HTTPHandler) Health(w http.ResponseWriter, r *http.Request) {
	respond(w, http.StatusOK, map[string]string{"status": "ok", "service": "integration-ecosystem"})
}

// ─── Connectors ───────────────────────────────────────────────────────────────

// RegisterConnector godoc
// POST /v1/connectors
func (h *HTTPHandler) RegisterConnector(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ConnectorID         string `json:"connector_id"`
		BrandID             string `json:"brand_id"`
		DataResidencyRegion string `json:"data_residency_region"`
		ConnectorName       string `json:"connector_name"`
		ConnectorType       string `json:"connector_type"`
		ProviderName        string `json:"provider_name"`
		AuthType            string `json:"auth_type"`
		VaultCredentialPath string `json:"vault_credential_path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}

	if req.ConnectorID == "" {
		req.ConnectorID = newUUID()
	}

	tenantID := GetTenantID(r.Context())
	err := h.connectorUsecase.RegisterConnector(r.Context(), connectorUC.RegisterConnectorRequest{
		ConnectorID:         req.ConnectorID,
		TenantID:            tenantID,
		BrandID:             req.BrandID,
		DataResidencyRegion: req.DataResidencyRegion,
		ConnectorName:       req.ConnectorName,
		ConnectorType:       req.ConnectorType,
		ProviderName:        req.ProviderName,
		AuthType:            req.AuthType,
		VaultCredentialPath: req.VaultCredentialPath,
	})
	if err != nil {
		h.logger.ErrorContext(r.Context(), "RegisterConnector failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error())
		return
	}

	respond(w, http.StatusCreated, map[string]string{"connector_id": req.ConnectorID})
}

// ListConnectors godoc
// GET /v1/connectors
func (h *HTTPHandler) ListConnectors(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	connType := r.URL.Query().Get("connector_type")
	status := r.URL.Query().Get("status")

	connectors, err := h.connectorUsecase.ListConnectors(r.Context(), tenantID, connType, status)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListConnectors failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list connectors.")
		return
	}

	if connectors == nil {
		respond(w, http.StatusOK, map[string]any{"connectors": []any{}})
		return
	}
	respond(w, http.StatusOK, map[string]any{"connectors": connectors})
}

// GetConnector godoc
// GET /v1/connectors/{id}
func (h *HTTPHandler) GetConnector(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Connector ID is required.")
		return
	}

	c, err := h.connectorUsecase.GetConnector(r.Context(), id)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "GetConnector failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to retrieve connector.")
		return
	}
	if c == nil {
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "Connector not found.")
		return
	}

	respond(w, http.StatusOK, c)
}

// ActivateConnector godoc
// POST /v1/connectors/{id}/activate
func (h *HTTPHandler) ActivateConnector(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Connector ID is required.")
		return
	}

	if err := h.connectorUsecase.ActivateConnector(r.Context(), id); err != nil {
		h.logger.ErrorContext(r.Context(), "ActivateConnector failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error())
		return
	}

	respond(w, http.StatusOK, map[string]string{"status": "ACTIVE"})
}

// SuspendConnector godoc
// POST /v1/connectors/{id}/suspend
func (h *HTTPHandler) SuspendConnector(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Connector ID is required.")
		return
	}

	var req struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	if err := h.connectorUsecase.SuspendConnector(r.Context(), id, req.Reason); err != nil {
		h.logger.ErrorContext(r.Context(), "SuspendConnector failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error())
		return
	}

	respond(w, http.StatusOK, map[string]string{"status": "SUSPENDED"})
}

// RetireConnector godoc
// POST /v1/connectors/{id}/retire
func (h *HTTPHandler) RetireConnector(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Connector ID is required.")
		return
	}

	if err := h.connectorUsecase.RetireConnector(r.Context(), id); err != nil {
		h.logger.ErrorContext(r.Context(), "RetireConnector failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error())
		return
	}

	respond(w, http.StatusOK, map[string]string{"status": "RETIRED"})
}

// ─── DLQ ──────────────────────────────────────────────────────────────────────

// EnqueueDLQ godoc
// POST /v1/dlq
func (h *HTTPHandler) EnqueueDLQ(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DLQID               string `json:"dlq_id"`
		ConnectorID         string `json:"connector_id"`
		DataResidencyRegion string `json:"data_residency_region"`
		EventType           string `json:"event_type"`
		PayloadJSON         string `json:"payload_json"`
		FailureReason       string `json:"failure_reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}

	if req.DLQID == "" {
		req.DLQID = newUUID()
	}

	tenantID := GetTenantID(r.Context())
	err := h.dlqUsecase.EnqueueRecord(r.Context(), dlqUC.EnqueueRequest{
		DLQID:               req.DLQID,
		ConnectorID:         req.ConnectorID,
		TenantID:            tenantID,
		DataResidencyRegion: req.DataResidencyRegion,
		EventType:           req.EventType,
		PayloadJSON:         req.PayloadJSON,
		FailureReason:       req.FailureReason,
	})
	if err != nil {
		h.logger.ErrorContext(r.Context(), "EnqueueDLQ failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error())
		return
	}

	respond(w, http.StatusCreated, map[string]string{"dlq_id": req.DLQID})
}

// ListDLQ godoc
// GET /v1/dlq
func (h *HTTPHandler) ListDLQ(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	limit := 50

	records, err := h.dlqUsecase.ListPending(r.Context(), tenantID, limit)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListDLQ failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list DLQ records.")
		return
	}

	if records == nil {
		respond(w, http.StatusOK, map[string]any{"records": []any{}})
		return
	}
	respond(w, http.StatusOK, map[string]any{"records": records})
}

// GetDLQRecord godoc
// GET /v1/dlq/{id}
func (h *HTTPHandler) GetDLQRecord(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "DLQ record ID is required.")
		return
	}

	rec, err := h.dlqUsecase.GetRecord(r.Context(), id)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "GetDLQRecord failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to retrieve DLQ record.")
		return
	}
	if rec == nil {
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "DLQ record not found.")
		return
	}

	respond(w, http.StatusOK, rec)
}

// ReprocessDLQ godoc
// POST /v1/dlq/{id}/reprocess
func (h *HTTPHandler) ReprocessDLQ(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "DLQ record ID is required.")
		return
	}

	if err := h.dlqUsecase.ReprocessRecord(r.Context(), id); err != nil {
		h.logger.ErrorContext(r.Context(), "ReprocessDLQ failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error())
		return
	}

	respond(w, http.StatusOK, map[string]string{"status": "REPROCESSED"})
}

// WriteOffDLQ godoc
// POST /v1/dlq/{id}/write-off
func (h *HTTPHandler) WriteOffDLQ(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "DLQ record ID is required.")
		return
	}

	if err := h.dlqUsecase.WriteOffRecord(r.Context(), id); err != nil {
		h.logger.ErrorContext(r.Context(), "WriteOffDLQ failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error())
		return
	}

	respond(w, http.StatusOK, map[string]string{"status": "WRITTEN_OFF"})
}
