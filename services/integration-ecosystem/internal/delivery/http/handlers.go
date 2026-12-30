package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	linealertUC "zoikonex/integration-ecosystem/internal/usecase/linealert"
	manualchangeUC "zoikonex/integration-ecosystem/internal/usecase/manualchange"
	oncallUC "zoikonex/integration-ecosystem/internal/usecase/oncall"
	sftpfilesUC "zoikonex/integration-ecosystem/internal/usecase/sftpfiles"

	"zoikonex/integration-ecosystem/internal/delivery/http/mapper"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	domdlq "zoikonex/integration-ecosystem/internal/domain/dlq"
	"zoikonex/integration-ecosystem/internal/domain/externalid"
	dommap "zoikonex/integration-ecosystem/internal/domain/mapping"
	domwh "zoikonex/integration-ecosystem/internal/domain/webhook"
	"zoikonex/integration-ecosystem/internal/repository/egress"
	pgstore "zoikonex/integration-ecosystem/internal/repository/postgres"
	"zoikonex/integration-ecosystem/internal/scheduler"
	callbackUC "zoikonex/integration-ecosystem/internal/usecase/callback"
	capabilityUC "zoikonex/integration-ecosystem/internal/usecase/capability"
	connectorUC "zoikonex/integration-ecosystem/internal/usecase/connector"
	dlqUC "zoikonex/integration-ecosystem/internal/usecase/dlq"
	docproposalUC "zoikonex/integration-ecosystem/internal/usecase/docproposal"
	guardrailUC "zoikonex/integration-ecosystem/internal/usecase/guardrail"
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
	// ledgerReadable: whether reconciliation can read the ledger leg here.
	ledgerReadable bool
	// providerBreakerWired: whether provider calls pass the breaker/bulkhead.
	providerBreakerWired bool
	// inboundWebhookUsecase backs the §17.1 inbound gateway. Nil when the secret
	// sealing key is unset, in which case the route answers 503 naming the
	// missing variable — the same fail-closed shape the credential routes use.
	// It must never degrade to accepting unverified traffic.
	inboundWebhookUsecase *inboundUC.Usecase
	// environment selects which endpoint row verifies a delivery, so a sandbox
	// credential cannot authenticate production traffic (INT-LCM-010).
	environment string
	// egressGuard is the same guard the dispatcher and the provider client
	// enforce with, so POST /v1/egress/validate cannot disagree with what
	// actually happens at dispatch (INT-SEC-013/015).
	egressGuard *egress.Guard
	// externalIDRepo backs the §9 registry. Read-and-write but with no
	// orchestration of its own, so the handler uses the repository directly —
	// the same reasoning as attemptRepo and extRepo above.
	externalIDRepo externalid.Repository
	// capabilitySeeder bulk-registers an adapter's catalogue against a connector.
	capabilitySeeder *capabilityUC.Seeder
	// mappings backs the INT-ARC-012 registry. Read-and-write with its rules in
	// the domain, so the handler uses the repository directly.
	mappings dommap.Repository
	// docProposalUsecase backs AI-assisted connector onboarding. Nil when no
	// model is configured, in which case those routes answer 503 — a connector
	// can always be configured by hand, so the feature is additive and its
	// absence must not block onboarding.
	docProposalUsecase docproposalUC.Usecase
	// resultCodes backs the §8 result-code registry. Writes go through a usecase
	// because each change emits an evidence event.
	resultCodes resultCodeService
	// guardrails manages UAT test subscribers, rate policies and brand
	// authorizations. Nil answers 503 on those routes.
	guardrails *guardrailUC.Usecase
	// callbacks receives provider notifications and manages their endpoints.
	callbacks      *callbackUC.Usecase
	callbackConfig CallbackConfig
	// sftpFiles lists and previews files on MFT_SFTP connectors (#191).
	// Nil when no credential resolver is configured.
	sftpFiles *sftpfilesUC.Usecase
	// manualChanges records manual provider-portal changes (section 6).
	manualChanges *manualchangeUC.Usecase
	// lineAlerts holds the port-out and SIM-change customer alerts (D08, #196).
	lineAlerts *linealertUC.Settings
	// oncall holds the on-call rota (closure item 32).
	oncall *oncallUC.Service
	// successes finds a connector's newest successful provider call.
	successes capabilityUC.SuccessFinder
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
	egressGuard *egress.Guard,
	externalIDRepo externalid.Repository,
	capabilitySeeder *capabilityUC.Seeder,
	mappings dommap.Repository,
	docProposalUsecase docproposalUC.Usecase,
	resultCodes resultCodeService,
	guardrails *guardrailUC.Usecase,
	callbacks *callbackUC.Usecase,
	callbackConfig CallbackConfig,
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
		egressGuard:           egressGuard,
		externalIDRepo:        externalIDRepo,
		capabilitySeeder:      capabilitySeeder,
		mappings:              mappings,
		docProposalUsecase:    docProposalUsecase,
		resultCodes:           resultCodes,
		guardrails:            guardrails,
		callbacks:             callbacks,
		callbackConfig:        callbackConfig,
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
		TenantID            string `json:"tenant_id"`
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
		UATMode             string `json:"uat_mode"`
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

	// The tenant is the authenticated one. The auth middleware has already applied
	// the platform-admin X-Tenant-ID override, so the context is the single
	// answer. A tenant_id in the body is accepted only when it agrees: trusting it
	// let any tenant admin create a connector inside another tenant.
	tenantID := normalizeID(GetTenantID(r.Context()))
	if tenantID == "" || !isValidUUID(tenantID) {
		respondHTTPError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "no tenant on the authenticated request")
		return
	}
	if bodyTenant := normalizeID(req.TenantID); bodyTenant != "" && bodyTenant != tenantID {
		respondHTTPError(w, r, http.StatusForbidden, "TENANT_MISMATCH",
			"tenant_id in the body does not match the authenticated tenant; platform staff select a tenant with the X-Tenant-ID header")
		return
	}

	// brand_id may name a brand under the tenant (a sub-brand's connector) or be
	// omitted for a tenant-wide one. An unparseable id is refused rather than
	// silently becoming the all-zero brand.
	brandID := normalizeID(req.BrandID)
	if brandID == "" {
		brandID = normalizeID(GetBrandID(r.Context()))
	}
	if brandID == "" {
		brandID = "00000000-0000-0000-0000-000000000000"
	} else if !isValidUUID(brandID) {
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "brand_id is not a valid UUID")
		return
	}

	// Never caller-supplied. A path from the body would let a tenant aim its
	// connector at another tenant's secrets; the derived path is set when the
	// credential is submitted (POST /v1/connectors/{id}/credentials), and until
	// then this placeholder resolves nothing.
	req.VaultCredentialPath = fmt.Sprintf("zoikonex/pending/tenants/%s/connectors/%s", tenantID, req.ConnectorID)

	// No other field is defaulted here. Connector type and auth type are
	// validated by the domain; the §4.1 topology (contracting entity, funds flow,
	// regulated role, revenue presentation, …) is a legal and financial
	// declaration. Defaulting it — this handler used to fill in "GROSS" revenue
	// presentation and a contracting entity — produced declarations nobody made
	// and satisfied the production-activation gate with them. Left empty, the
	// connector registers as DRAFT and production activation stays blocked until
	// the topology is declared.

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
		UATMode:             req.UATMode,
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

	// Guard: tenantID must be a valid UUID before it reaches the DB. An empty
	// string or a non-UUID value would cause PostgreSQL's ::uuid cast to fail
	// with a syntax error, which surfaces as an opaque 500. RequireTenantID
	// already rejects empty strings; this catches the malformed-but-non-empty
	// case (e.g. a prefixed ID that normalizeID didn't strip, or a dev token
	// with a placeholder value).
	if !isValidUUID(tenantID) {
		h.logger.WarnContext(r.Context(), "ListConnectors: tenantID is not a valid UUID",
			slog.String("tenant_id", tenantID))
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT",
			"Tenant ID from token is not a valid UUID. Please re-authenticate.")
		return
	}

	connectors, err := h.connectorUsecase.ListConnectors(r.Context(), tenantID, connType, status)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListConnectors failed",
			slog.String("error", err.Error()),
			slog.String("tenant_id", tenantID),
		)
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
		if errors.Is(err, connectorUC.ErrConnectorNotFound) {
			// Another tenant's connector answers exactly like a missing one.
			respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "Connector not found.")
			return
		}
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
		if errors.Is(err, connectorUC.ErrConnectorNotFound) {
			// Another tenant's connector answers exactly like a missing one.
			respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "Connector not found.")
			return
		}
		h.logger.ErrorContext(r.Context(), "SuspendConnector failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error())
		return
	}

	respond(w, http.StatusOK, map[string]string{"status": "SUSPENDED"})
}

// ResumeConnector godoc
// POST /v1/connectors/{id}/resume
//
// Returns a suspended connector to the state it was suspended from.
func (h *HTTPHandler) ResumeConnector(w http.ResponseWriter, r *http.Request) {
	status, err := h.connectorUsecase.ResumeConnector(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeConnectorChangeError(w, r, "ResumeConnector", err)
		return
	}
	respond(w, http.StatusOK, map[string]string{"status": status})
}

// SetConnectorTimeout godoc
// PATCH /v1/connectors/{id}/timeout
func (h *HTTPHandler) SetConnectorTimeout(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TimeoutMs int `json:"timeout_ms"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	c, err := h.connectorUsecase.SetTimeout(r.Context(), r.PathValue("id"), req.TimeoutMs, ActorFromContext(r.Context()))
	if err != nil {
		h.writeConnectorChangeError(w, r, "SetConnectorTimeout", err)
		return
	}
	respond(w, http.StatusOK, mapper.MapToConnectorResponse(c))
}

func (h *HTTPHandler) writeConnectorChangeError(w http.ResponseWriter, r *http.Request, op string, err error) {
	switch {
	case errors.Is(err, connectorUC.ErrConnectorNotFound):
		// Another tenant's connector answers exactly like a missing one.
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "Connector not found.")
	case errors.Is(err, connector.ErrInvalidConnectorState), errors.Is(err, connector.ErrTimeoutOutOfRange),
		errors.Is(err, connector.ErrTimeoutUnchanged):
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error())
	default:
		h.logger.ErrorContext(r.Context(), op+" failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "the request could not be completed; it has been logged")
	}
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
		if errors.Is(err, connectorUC.ErrConnectorNotFound) {
			// Another tenant's connector answers exactly like a missing one.
			respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "Connector not found.")
			return
		}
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

	// connector_id comes from the body, so it must name a connector of the
	// caller's tenant (#71). Otherwise the record is filed under this tenant
	// while naming another tenant's connector. Another tenant's connector, a
	// missing one and a malformed id all answer the same 404. An empty id is
	// left to the record's own validation.
	if req.ConnectorID != "" {
		if !isValidUUID(req.ConnectorID) {
			respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "Connector not found.")
			return
		}
		conn, err := h.connectorUsecase.GetConnector(r.Context(), req.ConnectorID)
		if err != nil {
			h.logger.ErrorContext(r.Context(), "EnqueueDLQ connector lookup failed", slog.String("error", err.Error()))
			respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not verify the connector.")
			return
		}
		if conn == nil {
			respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "Connector not found.")
			return
		}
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

// dlqActionBody is what INT-REL-005 requires an operator to supply. The actor is
// deliberately absent: it comes from the verified JWT, never from the body.
type dlqActionBody struct {
	Reason        string `json:"reason"`
	CaseReference string `json:"case_reference"`
}

// readDLQAction decodes and attributes an action request.
func (h *HTTPHandler) readDLQAction(w http.ResponseWriter, r *http.Request) (dlqUC.ActionRequest, bool) {
	var body dlqActionBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT",
			"a JSON body with reason and case_reference is required")
		return dlqUC.ActionRequest{}, false
	}
	return dlqUC.ActionRequest{
		Reason:        body.Reason,
		CaseReference: body.CaseReference,
		Actor:         ActorFromContext(r.Context()),
		CorrelationID: GetCorrelationID(r.Context()),
	}, true
}

// writeDLQActionError maps the governance refusals onto status codes. They are
// operator errors rather than server faults, and each names the control that
// refused so the operator can act on it.
func (h *HTTPHandler) writeDLQActionError(w http.ResponseWriter, r *http.Request, op string, err error) {
	switch {
	case errors.Is(err, domdlq.ErrReasonRequired), errors.Is(err, domdlq.ErrCaseReferenceRequired):
		respondHTTPError(w, r, http.StatusBadRequest, "ACTION_REASON_REQUIRED", err.Error())
	case errors.Is(err, domdlq.ErrActorUnknown):
		respondHTTPError(w, r, http.StatusForbidden, "ACTOR_UNKNOWN", err.Error())
	case errors.Is(err, domdlq.ErrSelfApproval):
		respondHTTPError(w, r, http.StatusConflict, "MAKER_CHECKER_VIOLATION", err.Error())
	case errors.Is(err, domdlq.ErrActionNotPending):
		respondHTTPError(w, r, http.StatusNotFound, "ACTION_NOT_PENDING", err.Error())
	default:
		h.logger.ErrorContext(r.Context(), op+" failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error())
	}
}

// ReprocessDLQ godoc
// POST /v1/dlq/{id}/reprocess
//
// INT-REL-005: an authorized operator action carrying a reason and a case
// reference, producing evidence, re-evaluating current tenant policy before it
// runs. It previously took no body, carried no scope, and recorded nothing.
func (h *HTTPHandler) ReprocessDLQ(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "DLQ record ID is required.")
		return
	}
	req, ok := h.readDLQAction(w, r)
	if !ok {
		return
	}

	action, err := h.dlqUsecase.ReprocessRecord(r.Context(), id, req)
	if err != nil {
		h.writeDLQActionError(w, r, "ReprocessDLQ", err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"status": "REPROCESSED", "action": action})
}

// RequestDLQWriteOff godoc
// POST /v1/dlq/{id}/write-off
//
// Opens a write-off for approval; it does not write anything off. INT-REL-006
// maker-checker — abandoning a failed message permanently takes two identities,
// and this was previously one unscoped POST with no body.
func (h *HTTPHandler) RequestDLQWriteOff(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "DLQ record ID is required.")
		return
	}
	req, ok := h.readDLQAction(w, r)
	if !ok {
		return
	}

	action, err := h.dlqUsecase.RequestWriteOff(r.Context(), id, req)
	if err != nil {
		h.writeDLQActionError(w, r, "RequestDLQWriteOff", err)
		return
	}
	respond(w, http.StatusAccepted, map[string]any{
		"status": "PENDING_APPROVAL",
		"action": action,
		"note":   "a different identity holding integration:dlq:approve must approve this write-off",
	})
}

// ApproveDLQWriteOff godoc
// POST /v1/dlq/actions/{action_id}/approve
//
// The checker half. A self-approval is refused by a CHECK constraint on
// dlq_actions, so granting both scopes to one identity surfaces as a 409 rather
// than as a silently self-approved write-off.
func (h *HTTPHandler) ApproveDLQWriteOff(w http.ResponseWriter, r *http.Request) {
	actionID := r.PathValue("action_id")
	if actionID == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "action ID is required.")
		return
	}

	action, err := h.dlqUsecase.ApproveWriteOff(r.Context(), actionID, ActorFromContext(r.Context()))
	if err != nil {
		h.writeDLQActionError(w, r, "ApproveDLQWriteOff", err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"status": "WRITTEN_OFF", "action": action})
}

// ListDLQActions godoc
// GET /v1/dlq/{id}/actions
//
// The governance history for one record: who replayed it, who asked to write it
// off, who approved, and under what case.
func (h *HTTPHandler) ListDLQActions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "DLQ record ID is required.")
		return
	}

	actions, err := h.dlqUsecase.ListActions(r.Context(), id)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListDLQActions failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list DLQ actions.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"actions": actions})
}
