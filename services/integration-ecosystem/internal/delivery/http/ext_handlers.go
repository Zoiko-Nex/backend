package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"

	pgstore "zoikonex/integration-ecosystem/internal/repository/postgres"
)

// ListQuarantineRecords returns quarantined payloads for inspection (§27.2).
func (h *HTTPHandler) ListQuarantineRecords(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	items, err := h.extRepo.ListQuarantineRecords(r.Context(), tenantID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListQuarantineRecords failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list quarantine records.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"records": items})
}

// ListMFTProfiles returns registered Managed File Transfer profiles (§19).
func (h *HTTPHandler) ListMFTProfiles(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	items, err := h.extRepo.ListFileProfiles(r.Context(), tenantID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListMFTProfiles failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list file profiles.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"profiles": items})
}

// ListMFTTransfers returns file transfer execution logs (§19.3).
func (h *HTTPHandler) ListMFTTransfers(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	items, err := h.extRepo.ListFileTransfers(r.Context(), tenantID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListMFTTransfers failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list file transfers.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"transfers": items})
}

// ListReconciliationProfiles returns configured 3-way reconciliation profiles (§28).
func (h *HTTPHandler) ListReconciliationProfiles(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	items, err := h.extRepo.ListReconciliationProfiles(r.Context(), tenantID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListReconciliationProfiles failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list reconciliation profiles.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"profiles": items})
}

// ListReconciliationRuns returns 3-way reconciliation execution results (§28).
func (h *HTTPHandler) ListReconciliationRuns(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	items, err := h.extRepo.ListReconciliationRuns(r.Context(), tenantID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListReconciliationRuns failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list reconciliation runs.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"runs": items})
}

// ValidateEgressTarget answers whether a destination would be permitted (§24).
//
// It asks the same guard that actually enforces egress on the webhook dispatcher
// and the provider invocation client. It used to ask a second, weaker
// implementation — internal/security.EgressValidator — which validated and then
// forgot, checked only the first DNS answer, and never re-checked at dial time.
//
// Two implementations of one control is worse than either alone: this route is
// what the console shows an operator, so a URL blessed here and refused at
// dispatch (or the reverse) is a verdict nobody can act on. INT-SEC-013 makes
// outbound destinations control-plane resources; there is one answer about them
// or the control does not exist.
func (h *HTTPHandler) ValidateEgressTarget(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TargetURL string `json:"target_url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "invalid request body")
		return
	}
	if h.egressGuard == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED",
			"egress policy is not configured")
		return
	}

	refuse := func(err error) {
		respond(w, http.StatusForbidden, map[string]any{
			"valid": false, "allowed": false, "error": err.Error(),
		})
	}

	u, err := h.egressGuard.ValidateURL(req.TargetURL)
	if err != nil {
		refuse(err)
		return
	}
	// Resolution is checked too, not just the shape of the URL: a hostname that
	// resolves into a blocked range is the case this endpoint exists to catch.
	resolved, err := h.egressGuard.ValidateDestination(r.Context(), u)
	if err != nil {
		refuse(err)
		return
	}

	addresses := make([]string, 0, len(resolved))
	for _, ip := range resolved {
		addresses = append(addresses, ip.String())
	}

	respond(w, http.StatusOK, map[string]any{
		"valid":   true,
		"allowed": true,
		"target":  u.String(),
		// Returned so an operator can see what the name resolved to at the moment
		// of the check. It is not a promise: the guard re-validates at dial time,
		// which is what closes the rebinding window.
		"resolved_addresses": addresses,
	})
}

// ─────────────────────────────────────────────────────────────────────────────
// §36 — Connections & Interfaces (INT-ARC-003)
// ─────────────────────────────────────────────────────────────────────────────

// ListConnections returns all integration connections for the authenticated tenant.
func (h *HTTPHandler) ListConnections(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	items, err := h.extRepo.ListConnections(r.Context(), tenantID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListConnections failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list connections.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"connections": items})
}

// CreateConnection registers a connection against a connector.
//
// This previously returned a fabricated 201 without inserting anything, so a
// connection created from the console did not exist and the next list call did
// not show it.
func (h *HTTPHandler) CreateConnection(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	var req struct {
		ConnectorID    string `json:"connector_id"`
		ConnectionName string `json:"connection_name"`
		Environment    string `json:"environment"`
		ConnectionMode string `json:"connection_mode"`
		Status         string `json:"status"`
		EndpointURL    string `json:"endpoint_url"`
		Region         string `json:"region"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body.")
		return
	}
	if req.ConnectorID == "" || req.ConnectionName == "" || req.Environment == "" || req.ConnectionMode == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT",
			"connector_id, connection_name, environment and connection_mode are required.")
		return
	}

	if problem := validateConnection(req.ConnectorID, req.Environment, req.ConnectionMode, req.Status, req.ConnectionName); problem != "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", problem)
		return
	}

	id, status, err := h.extRepo.CreateConnection(r.Context(), tenantID, pgstore.Connection{
		ConnectorID:    req.ConnectorID,
		ConnectionName: req.ConnectionName,
		Environment:    req.Environment,
		ConnectionMode: req.ConnectionMode,
		Status:         req.Status,
		EndpointURL:    req.EndpointURL,
		Region:         req.Region,
	})
	if errors.Is(err, pgstore.ErrConnectorNotFound) {
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "No such connector for this tenant.")
		return
	}
	if err != nil {
		h.logger.ErrorContext(r.Context(), "CreateConnection failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to create connection.")
		return
	}
	// The stored status, not an assumed "ACTIVE": a caller may create a
	// connection as QUARANTINE or READ_ONLY.
	respond(w, http.StatusCreated, map[string]any{"connection_id": id, "status": status})
}

// validateConnection mirrors the CHECK constraints of
// integration.integration_connections (migration 000010), so a bad value is a
// 400 naming the field instead of a database 500.
func validateConnection(connectorID, environment, mode, status, name string) string {
	if _, err := uuid.Parse(connectorID); err != nil {
		return "connector_id must be a UUID."
	}
	if len(name) > 120 {
		return "connection_name must be at most 120 characters."
	}
	switch environment {
	case "SANDBOX", "PRODUCTION":
	default:
		return "environment must be SANDBOX or PRODUCTION."
	}
	switch mode {
	case "DEDICATED_TENANT", "SHARED_PARTNER_MULTI_TENANT":
	default:
		return "connection_mode must be DEDICATED_TENANT or SHARED_PARTNER_MULTI_TENANT."
	}
	switch status {
	case "", "ACTIVE", "READ_ONLY", "INBOUND_DISABLED", "OUTBOUND_DISABLED", "QUARANTINE", "DISABLED":
	default:
		return "status must be one of ACTIVE, READ_ONLY, INBOUND_DISABLED, OUTBOUND_DISABLED, QUARANTINE, DISABLED."
	}
	return ""
}

// KillSwitchConnection sets a connection to DISABLED state (NFR-INT-05: ≤15 min kill switch).
// KillSwitchConnection disables one connection immediately (INT-ARC-003,
// NFR-INT-05: independently disableable within 15 minutes).
//
// This previously returned success without touching anything, which is the
// worst possible failure for an emergency control: the operator believes
// traffic has stopped and it has not. It now reports 404 when nothing matched
// rather than claiming a kill that did not happen.
func (h *HTTPHandler) KillSwitchConnection(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	connectionID := r.PathValue("id")

	var req struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if _, err := uuid.Parse(connectionID); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "connection id must be a UUID.")
		return
	}
	if strings.TrimSpace(req.Reason) == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "reason is required - a kill switch must record why.")
		return
	}
	if len(req.Reason) > 500 {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "reason must be at most 500 characters.")
		return
	}

	killed, err := h.extRepo.KillSwitchConnection(r.Context(), tenantID, connectionID, req.Reason)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "KillSwitchConnection failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Kill switch failed.")
		return
	}
	if !killed {
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "No such connection for this tenant.")
		return
	}

	h.logger.WarnContext(r.Context(), "connection kill switch engaged",
		slog.String("connection_id", connectionID), slog.String("reason", req.Reason))
	respond(w, http.StatusOK, map[string]any{
		"connection_id": connectionID,
		"status":        "DISABLED",
		"reason":        req.Reason,
	})
}

// ListInterfaces returns interfaces for a given connection (§36).
func (h *HTTPHandler) ListInterfaces(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	connectionID := r.PathValue("id")

	items, err := h.extRepo.ListInterfaces(r.Context(), tenantID, connectionID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListInterfaces failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list interfaces.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"interfaces": items})
}

// GetConnectionHealth returns the latest health snapshot for a connection (§29, INT-OBS-004).
// GetConnectionHealth returns the most recent health snapshot for a connection.
//
// A connection that has never been probed answers 404 rather than a synthetic
// "HEALTHY". "We have never checked" and "it is fine" are different facts, and
// collapsing them is how a dead integration reads as green on a dashboard.
func (h *HTTPHandler) GetConnectionHealth(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	connectionID := r.PathValue("id")
	if _, err := uuid.Parse(connectionID); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "connection id must be a UUID.")
		return
	}

	snapshot, err := h.extRepo.GetConnectionHealth(r.Context(), tenantID, connectionID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "GetConnectionHealth failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to read connection health.")
		return
	}
	if snapshot == nil {
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "This connection has never been health-probed.")
		return
	}
	respond(w, http.StatusOK, snapshot)
}

// ─────────────────────────────────────────────────────────────────────────────
// §36 — Schema & Mapping Registry
// ─────────────────────────────────────────────────────────────────────────────

// ListSchemaVersions returns registered schema versions (INT-API-006).
func (h *HTTPHandler) ListSchemaVersions(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	items, err := h.extRepo.ListSchemaVersions(r.Context(), tenantID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListSchemaVersions failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list schema versions.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"schema_versions": items})
}

// ListMappingVersions returns registered mapping versions (INT-ARC-012).
func (h *HTTPHandler) ListMappingVersions(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	items, err := h.extRepo.ListMappingVersions(r.Context(), tenantID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListMappingVersions failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list mapping versions.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"mapping_versions": items})
}

// ─────────────────────────────────────────────────────────────────────────────
// §36 — SLA & Rate Limit Profiles
// ─────────────────────────────────────────────────────────────────────────────

// ListSLAProfiles returns configured SLA profiles (INT-API-018).
func (h *HTTPHandler) ListSLAProfiles(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	items, err := h.extRepo.ListSLAProfiles(r.Context(), tenantID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListSLAProfiles failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list SLA profiles.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"sla_profiles": items})
}

// ListRateLimitProfiles returns configured rate limit profiles (INT-API-019).
func (h *HTTPHandler) ListRateLimitProfiles(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	items, err := h.extRepo.ListRateLimitProfiles(r.Context(), tenantID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListRateLimitProfiles failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list rate limit profiles.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"rate_limit_profiles": items})
}

// ─────────────────────────────────────────────────────────────────────────────
// §22 — Telecom Gateway Handlers
// ─────────────────────────────────────────────────────────────────────────────

// ListTelecomGateways returns registered telecom gateways (§22).
func (h *HTTPHandler) ListTelecomGateways(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	items, err := h.extRepo.ListTelecomGateways(r.Context(), tenantID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListTelecomGateways failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list telecom gateways.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"gateways": items})
}

// GetTelecomGatewaySession returns the most recent bind session for a gateway.
//
// 404 when the gateway has never bound. A synthetic "BOUND" would make a dead
// SMPP link read as healthy, which is the opposite of what this endpoint is for.
func (h *HTTPHandler) GetTelecomGatewaySession(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	gatewayID := r.PathValue("id")

	session, err := h.extRepo.GetGatewaySession(r.Context(), tenantID, gatewayID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "GetTelecomGatewaySession failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to read gateway session.")
		return
	}
	if session == nil {
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "This gateway has no recorded bind session.")
		return
	}
	respond(w, http.StatusOK, session)
}

func (h *HTTPHandler) ListRoamingBatches(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	items, err := h.extRepo.ListRoamingBatches(r.Context(), tenantID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListRoamingBatches failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list roaming batches.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"batches": items})
}

func (h *HTTPHandler) ListESIMProfiles(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	items, err := h.extRepo.ListESIMProfiles(r.Context(), tenantID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListESIMProfiles failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list eSIM profiles.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"esim_profiles": items})
}

func (h *HTTPHandler) ListPortabilityRequests(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	items, err := h.extRepo.ListPortabilityRequests(r.Context(), tenantID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListPortabilityRequests failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list portability requests.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"portability_requests": items})
}

// ─────────────────────────────────────────────────────────────────────────────
// §20 — AS2 / B2B Handlers
// ─────────────────────────────────────────────────────────────────────────────

// ListAS2Partners returns configured AS2 B2B partners (INT-B2B-001).
func (h *HTTPHandler) ListAS2Partners(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	items, err := h.extRepo.ListAS2Partners(r.Context(), tenantID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListAS2Partners failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list AS2 partners.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"as2_partners": items})
}

func (h *HTTPHandler) ListAS2Exchanges(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	items, err := h.extRepo.ListAS2Exchanges(r.Context(), tenantID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListAS2Exchanges failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list AS2 exchanges.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"exchanges": items})
}

func (h *HTTPHandler) ListAS2Certificates(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	items, err := h.extRepo.ListAS2Certificates(r.Context(), tenantID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListAS2Certificates failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list AS2 certificates.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"certificates": items})
}

// ─────────────────────────────────────────────────────────────────────────────
// §23 — mTLS Security Profile Handlers
// ─────────────────────────────────────────────────────────────────────────────

// ListMTLSProfiles returns mTLS profiles for high-risk partner connections (ADR-013, INT-SEC-005).
func (h *HTTPHandler) ListMTLSProfiles(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	items, err := h.extRepo.ListMTLSProfiles(r.Context(), tenantID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListMTLSProfiles failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list mTLS profiles.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"mtls_profiles": items})
}

// mtlsProfileRequest is the body of POST /v1/security/mtls-profiles. A profile
// belongs to one connection and carries Vault paths only (INT-SEC-007).
type mtlsProfileRequest struct {
	ConnectionID        string `json:"connection_id"`
	ClientCertVaultPath string `json:"client_cert_vault_path"`
	CABundleVaultPath   string `json:"ca_bundle_vault_path"`
	ServerNameIndicator string `json:"server_name_indicator"`
	RiskTier            string `json:"risk_tier"`
	TLSMinVersion       string `json:"tls_min_version"`
}

// validate returns the first problem with the request, or "" when it is fine.
// Every check mirrors a constraint in migration 000010, so bad input is a 400
// naming the field instead of a 500 from the database.
func (q mtlsProfileRequest) validate() string {
	if _, err := uuid.Parse(q.ConnectionID); err != nil {
		return "connection_id must be the UUID of one of this tenant's connections."
	}
	for _, f := range []struct{ name, value string }{
		{"client_cert_vault_path", q.ClientCertVaultPath},
		{"ca_bundle_vault_path", q.CABundleVaultPath},
	} {
		if strings.TrimSpace(f.value) == "" {
			return f.name + " is required."
		}
		if len(f.value) > 500 {
			return f.name + " must be at most 500 characters."
		}
		// A path, never the material itself: a pasted PEM would put a
		// certificate or private key in this table and in logs.
		if strings.Contains(f.value, "-----BEGIN") || strings.ContainsAny(f.value, "\r\n") {
			return f.name + " must be a Vault path, not certificate or key content."
		}
	}
	if len(q.ServerNameIndicator) > 255 {
		return "server_name_indicator must be at most 255 characters."
	}
	switch q.RiskTier {
	case "", "HIGH", "MEDIUM", "LOW":
	default:
		return "risk_tier must be HIGH, MEDIUM or LOW."
	}
	switch q.TLSMinVersion {
	case "", "TLS1.2", "TLS1.3":
	default:
		return "tls_min_version must be TLS1.2 or TLS1.3 (TLS 1.0/1.1 are prohibited)."
	}
	return ""
}

// CreateMTLSProfile registers an mTLS profile against one of the tenant's
// connections. Certificates are bound in Vault; this records where.
func (h *HTTPHandler) CreateMTLSProfile(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	var req mtlsProfileRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body.")
		return
	}
	if problem := req.validate(); problem != "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", problem)
		return
	}

	id, err := h.extRepo.CreateMTLSProfile(r.Context(), tenantID, pgstore.NewMTLSProfile{
		ConnectionID:        req.ConnectionID,
		RiskTier:            req.RiskTier,
		ClientCertVaultPath: req.ClientCertVaultPath,
		CABundleVaultPath:   req.CABundleVaultPath,
		ServerNameIndicator: req.ServerNameIndicator,
		TLSMinVersion:       req.TLSMinVersion,
	})
	if errors.Is(err, pgstore.ErrConnectionNotFound) {
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "No such connection for this tenant.")
		return
	}
	if err != nil {
		h.logger.ErrorContext(r.Context(), "CreateMTLSProfile failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to create mTLS profile.")
		return
	}
	respond(w, http.StatusCreated, map[string]any{"mtls_profile_id": id, "status": "ACTIVE"})
}

// ─────────────────────────────────────────────────────────────────────────────
// §11 — IDD (Integration Design Document) Registry
// ─────────────────────────────────────────────────────────────────────────────

func (h *HTTPHandler) ListIDDs(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	items, err := h.extRepo.ListIDDs(r.Context(), tenantID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListIDDs failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list IDDs.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"idds": items})
}
