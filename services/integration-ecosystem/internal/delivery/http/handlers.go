package http

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"zoikonex/integration-ecosystem/internal/delivery/http/mapper"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	domwh "zoikonex/integration-ecosystem/internal/domain/webhook"
	pgstore "zoikonex/integration-ecosystem/internal/repository/postgres"
	"zoikonex/integration-ecosystem/internal/scheduler"
	capabilityUC "zoikonex/integration-ecosystem/internal/usecase/capability"
	connectorUC "zoikonex/integration-ecosystem/internal/usecase/connector"
	dlqUC "zoikonex/integration-ecosystem/internal/usecase/dlq"
	inboundUC "zoikonex/integration-ecosystem/internal/usecase/inboundwebhook"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
	onboardingUC "zoikonex/integration-ecosystem/internal/usecase/onboarding"
	providergatewayUC "zoikonex/integration-ecosystem/internal/usecase/providergateway"
	webhookUC "zoikonex/integration-ecosystem/internal/usecase/webhook"
)

// HTTPHandler holds all usecase dependencies for the HTTP delivery layer.
type HTTPHandler struct {
	logger            *slog.Logger
	connectorUsecase  connectorUC.ConnectorUsecase
	dlqUsecase        dlqUC.DLQUsecase
	capabilityUsecase capabilityUC.Usecase
	invocationUsecase invocationUC.Usecase
	webhookUsecase    webhookUC.SubscriptionUsecase
	fanoutUsecase     webhookUC.FanoutUsecase
	// attemptRepo backs the ED-2026-08 §7.2 attempt-history endpoint. Read-only
	// history, so the handler reads the repository directly rather than adding a
	// usecase that would only forward the call.
	attemptRepo domwh.AttemptRepository
	// onboardingUsecase backs credential submission (§4.4) and maker-checker
	// activation (§10). Nil when Vault is not configured, in which case those
	// routes answer 503 rather than the service refusing to boot.
	onboardingUsecase onboardingUC.Usecase
	// providerGateway serves the ED-2026-08 §6 canonical contract. Nil when the
	// outbound gateway is unconfigured, in which case those routes answer 503.
	providerGateway providergatewayUC.Usecase
	recRunner       *scheduler.ReconciliationRunner
	// extRepo backs the INT-EXT-001 read models (connections, interfaces,
	// schema/mapping versions, SLA and rate-limit profiles, gateways, AS2
	// partners, mTLS profiles, health snapshots). Read-mostly registries, so
	// the handler reads the repository directly rather than adding usecases
	// that would only forward the call - same reasoning as attemptRepo above.
	extRepo *pgstore.ExtRepository
	// inboundWebhookUsecase backs the §17.1 inbound gateway. Nil when the secret
	// sealing key is unset, in which case the route answers 503 naming the
	// missing variable — the same fail-closed shape the credential routes use.
	// It must never degrade to accepting unverified traffic.
	inboundWebhookUsecase *inboundUC.Usecase
	// environment selects which endpoint row verifies a delivery, so a sandbox
	// credential cannot authenticate production traffic (INT-LCM-010).
	environment string
}

func NewHTTPHandler(
	logger *slog.Logger,
	connectorUsecase connectorUC.ConnectorUsecase,
	dlqUsecase dlqUC.DLQUsecase,
	capabilityUsecase capabilityUC.Usecase,
	invocationUsecase invocationUC.Usecase,
	webhookUsecase webhookUC.SubscriptionUsecase,
	fanoutUsecase webhookUC.FanoutUsecase,
	attemptRepo domwh.AttemptRepository,
	onboardingUsecase onboardingUC.Usecase,
	providerGateway providergatewayUC.Usecase,
	recRunner *scheduler.ReconciliationRunner,
	extRepo *pgstore.ExtRepository,
	inboundWebhookUsecase *inboundUC.Usecase,
	environment string,
) *HTTPHandler {
	return &HTTPHandler{
		logger:            logger,
		connectorUsecase:  connectorUsecase,
		dlqUsecase:        dlqUsecase,
		capabilityUsecase: capabilityUsecase,
		invocationUsecase: invocationUsecase,
		webhookUsecase:    webhookUsecase,
		fanoutUsecase:     fanoutUsecase,
		attemptRepo:       attemptRepo,
		onboardingUsecase: onboardingUsecase,
		providerGateway:   providerGateway,
		recRunner:         recRunner,
		extRepo:           extRepo,

		inboundWebhookUsecase: inboundWebhookUsecase,
		environment:           environment,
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

		// Callable configuration. Without base_url the connector can be registered
		// but never invoked, which is how every existing connector ended up.
		BaseURL            string `json:"base_url"`
		APIVersion         string `json:"api_version"`
		HealthCheckURL     string `json:"health_check_url"`
		ContractVersion    string `json:"contract_version"`
		TimeoutMs          int    `json:"timeout_ms"`
		RateLimitPerMinute int    `json:"rate_limit_per_minute"`
		RetryPolicy        *struct {
			MaxAttempts    int    `json:"max_attempts"`
			BackoffSeconds int    `json:"backoff_seconds"`
			BackoffType    string `json:"backoff_type"`
		} `json:"retry_policy"`

		// ED-2026-08 §4.1 topology.
		TenancyMode         string `json:"tenancy_mode"`
		ContractingEntity   string `json:"contracting_entity"`
		CredentialScope     string `json:"credential_scope"`
		FundsFlowMode       string `json:"funds_flow_mode"`
		MerchantOrPayeeRole string `json:"merchant_or_payee_role"`
		RegulatedRole       string `json:"regulated_role"`
		DataProcessingRole  string `json:"data_processing_role"`
		RevenuePresentation string `json:"revenue_presentation"`
		ArrangementVersion  string `json:"arrangement_version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}

	if req.ConnectorID == "" {
		req.ConnectorID = newUUID()
	}

	var retry *connector.RetryPolicy
	if req.RetryPolicy != nil {
		retry = &connector.RetryPolicy{
			MaxAttempts:    req.RetryPolicy.MaxAttempts,
			BackoffSeconds: req.RetryPolicy.BackoffSeconds,
			BackoffType:    req.RetryPolicy.BackoffType,
		}
	}

	tenantID := GetTenantID(r.Context())
	brandID := req.BrandID
	if brandID == "" {
		brandID = GetBrandID(r.Context())
	}
	if brandID == "" {
		brandID = "00000000-0000-0000-0000-000000000000"
	}

	err := h.connectorUsecase.RegisterConnector(r.Context(), connectorUC.RegisterConnectorRequest{
		ConnectorID:         req.ConnectorID,
		TenantID:            tenantID,
		BrandID:             brandID,
		DataResidencyRegion: req.DataResidencyRegion,
		ConnectorName:       req.ConnectorName,
		ConnectorType:       req.ConnectorType,
		ProviderName:        req.ProviderName,
		AuthType:            req.AuthType,
		VaultCredentialPath: req.VaultCredentialPath,
		BaseURL:             req.BaseURL,
		APIVersion:          req.APIVersion,
		HealthCheckURL:      req.HealthCheckURL,
		ContractVersion:     req.ContractVersion,
		TimeoutMs:           req.TimeoutMs,
		RateLimitPerMinute:  req.RateLimitPerMinute,
		RetryPolicy:         retry,
		TenancyMode:         req.TenancyMode,
		ContractingEntity:   req.ContractingEntity,
		CredentialScope:     req.CredentialScope,
		FundsFlowMode:       req.FundsFlowMode,
		MerchantOrPayeeRole: req.MerchantOrPayeeRole,
		RegulatedRole:       req.RegulatedRole,
		DataProcessingRole:  req.DataProcessingRole,
		RevenuePresentation: req.RevenuePresentation,
		ArrangementVersion:  req.ArrangementVersion,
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

	respond(w, http.StatusOK, map[string]any{"connectors": mapper.MapToConnectorList(connectors)})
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

	respond(w, http.StatusOK, mapper.MapToConnectorResponse(c))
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

	respond(w, http.StatusOK, map[string]any{"records": mapper.MapToDLQRecordList(records)})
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

	respond(w, http.StatusOK, mapper.MapToDLQRecordResponse(rec))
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
