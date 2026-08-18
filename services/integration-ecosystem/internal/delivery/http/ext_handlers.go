package http

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/as2"
	"zoikonex/integration-ecosystem/internal/domain/telecom"
	"zoikonex/integration-ecosystem/internal/security"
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

// ValidateEgressTarget validates outbound destination target against SSRF policy (§24).
func (h *HTTPHandler) ValidateEgressTarget(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TargetURL string `json:"target_url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	validator := security.NewEgressValidator(nil)
	err := validator.ValidateTarget(req.TargetURL)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"valid":   false,
			"allowed": false,
			"error":   err.Error(),
		})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"valid":   true,
		"allowed": true,
		"target":  req.TargetURL,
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

// CreateConnection registers a new integration connection (§36, INT-ARC-003).
// NOTE: this handler still returns a hardcoded sample. No table backs it yet
// (migrations 000009/000010 created connections, interfaces, schema and
// mapping versions, SLA and rate-limit profiles, gateways, AS2 partners,
// mTLS profiles and health snapshots — but not this entity). It needs a
// migration before it can read real state; do not add more literals here.
func (h *HTTPHandler) CreateConnection(w http.ResponseWriter, r *http.Request) {
	var req map[string]any
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"connection_id": "conn-" + time.Now().Format("20060102150405"),
		"status":        "ACTIVE",
		"created_at":    time.Now().Format(time.RFC3339),
	})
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
	if req.Reason == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "reason is required - a kill switch must record why.")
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

// GetTelecomGatewaySession returns the live SMPP/SIP session state for a gateway (INT-TEL-001).
// NOTE: this handler still returns a hardcoded sample. No table backs it yet
// (migrations 000009/000010 created connections, interfaces, schema and
// mapping versions, SLA and rate-limit profiles, gateways, AS2 partners,
// mTLS profiles and health snapshots — but not this entity). It needs a
// migration before it can read real state; do not add more literals here.
func (h *HTTPHandler) GetTelecomGatewaySession(w http.ResponseWriter, r *http.Request) {
	gatewayID := r.PathValue("id")
	tenantID := GetTenantID(r.Context())
	connected := time.Now().Add(-6 * time.Hour)
	session := telecom.SMPPSession{
		GatewayID:     gatewayID,
		TenantID:      tenantID,
		ProviderName:  "MessageBird",
		SystemID:      "zoikonex_prod",
		BindState:     telecom.SMPPBindStateConnected,
		ThroughputTPS: 100,
		WindowSize:    10,
		IsRedundant:   true,
		ConnectedAt:   &connected,
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(session)
}

// ListRoamingBatches returns TAP3/NRTRDE batch processing records (INT-TEL-005/006).
// NOTE: this handler still returns a hardcoded sample. No table backs it yet
// (migrations 000009/000010 created connections, interfaces, schema and
// mapping versions, SLA and rate-limit profiles, gateways, AS2 partners,
// mTLS profiles and health snapshots — but not this entity). It needs a
// migration before it can read real state; do not add more literals here.
func (h *HTTPHandler) ListRoamingBatches(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	processed := time.Now().Add(-2 * time.Hour)
	batches := []telecom.RoamingBatch{
		{
			BatchID:          "tap-batch-8801",
			TenantID:         tenantID,
			PartnerName:      "BICS Clearing",
			FileType:         "TAP3",
			FileName:         "TDDE00ZOIKO_20260814_001.tap",
			SequenceNumber:   1001,
			ExpectedRecords:  4500,
			ActualRecords:    4500,
			ControlTotal:     12450.75,
			Currency:         "USD",
			State:            telecom.RoamingFileProcessed,
			ReceivedAt:       time.Now().Add(-4 * time.Hour),
			ProcessedAt:      &processed,
			TimelinessBreach: false,
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"batches": batches})
}

// ListESIMProfiles returns eSIM profile states (INT-TEL-007/008/009).
// NOTE: this handler still returns a hardcoded sample. No table backs it yet
// (migrations 000009/000010 created connections, interfaces, schema and
// mapping versions, SLA and rate-limit profiles, gateways, AS2 partners,
// mTLS profiles and health snapshots — but not this entity). It needs a
// migration before it can read real state; do not add more literals here.
func (h *HTTPHandler) ListESIMProfiles(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	profiles := []map[string]any{
		{
			"profile_id":       "esim-sub-1001",
			"tenant_id":        tenantID,
			"iccid":            "8944110068000012345",
			"profile_type":     "CONSUMER_SGP22",
			"rsp_spec_version": "SGP.22-v2.7",
			"state":            telecom.ESIMStateEnabled,
			// Activation code is a vault ref — never a raw value (INT-TEL-009)
			"activation_code_ref": "vault://esim-secrets/prod/sub-1001/activation-code",
			"matching_id_ref":     "vault://esim-secrets/prod/sub-1001/matching-id",
			"created_at":          time.Now().Add(-48 * time.Hour).Format(time.RFC3339),
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"esim_profiles": profiles})
}

// ListPortabilityRequests returns number portability requests (INT-TEL-011).
// NOTE: this handler still returns a hardcoded sample. No table backs it yet
// (migrations 000009/000010 created connections, interfaces, schema and
// mapping versions, SLA and rate-limit profiles, gateways, AS2 partners,
// mTLS profiles and health snapshots — but not this entity). It needs a
// migration before it can read real state; do not add more literals here.
func (h *HTTPHandler) ListPortabilityRequests(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	requests := []telecom.PortabilityRequest{
		{
			RequestID:         "port-req-7001",
			TenantID:          tenantID,
			JurisdictionCode:  "GB",
			MSISDN:            "+447911123456",
			DonorOperator:     "Vodafone GB",
			RecipientOperator: "ZoikoNex MVNO",
			RequestedAt:       time.Now().Add(-24 * time.Hour),
			Status:            "APPROVED",
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"portability_requests": requests})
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

// ListAS2Exchanges returns AS2 exchange records with MDN status (INT-B2B-002).
// NOTE: this handler still returns a hardcoded sample. No table backs it yet
// (migrations 000009/000010 created connections, interfaces, schema and
// mapping versions, SLA and rate-limit profiles, gateways, AS2 partners,
// mTLS profiles and health snapshots — but not this entity). It needs a
// migration before it can read real state; do not add more literals here.
func (h *HTTPHandler) ListAS2Exchanges(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	mdnAt := time.Now().Add(-1 * time.Hour)
	exchanges := []as2.AS2Exchange{
		{
			ExchangeID:    "exc-as2-5001",
			TenantID:      tenantID,
			PartnerID:     "as2-partner-001",
			MessageID:     "<MSG-ZN-20260814-001@zoikonex.com>",
			Direction:     "OUTBOUND",
			PayloadRef:    "s3://as2-archive/2026/08/roaming-settlement-001.edi",
			IsSigned:      true,
			IsEncrypted:   true,
			IsFinancial:   true,
			MDNMode:       "SYNC",
			MDNStatus:     as2.MDNStatusReceived,
			MDNReceivedAt: &mdnAt,
			EvidenceRef:   "evidence://int-exec/exc-as2-5001",
			CorrelationID: "corr-8800-settlement-batch-1",
			SentAt:        time.Now().Add(-65 * time.Minute),
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"exchanges": exchanges})
}

// ListAS2Certificates returns B2B certificate inventory (INT-B2B-003, INT-SEC-009).
// NOTE: this handler still returns a hardcoded sample. No table backs it yet
// (migrations 000009/000010 created connections, interfaces, schema and
// mapping versions, SLA and rate-limit profiles, gateways, AS2 partners,
// mTLS profiles and health snapshots — but not this entity). It needs a
// migration before it can read real state; do not add more literals here.
func (h *HTTPHandler) ListAS2Certificates(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	certs := []as2.AS2CertificateEntry{
		{
			CertID:       "cert-as2-001",
			AS2PartnerID: "as2-partner-001",
			TenantID:     tenantID,
			SerialNumber: "A1B2C3D4E5F6",
			Subject:      "CN=GSMA-SETTLEMENT-PROD,O=GSMA,C=GB",
			Issuer:       "CN=GlobalSign RSA CA,O=GlobalSign,C=BE",
			NotBefore:    time.Now().Add(-180 * 24 * time.Hour),
			NotAfter:     time.Now().Add(200 * 24 * time.Hour),
			AlertDays:    30,
			IsRevoked:    false,
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"certificates": certs})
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

// CreateMTLSProfile registers a new mTLS profile for a partner connection (ADR-013).
// NOTE: this handler still returns a hardcoded sample. No table backs it yet
// (migrations 000009/000010 created connections, interfaces, schema and
// mapping versions, SLA and rate-limit profiles, gateways, AS2 partners,
// mTLS profiles and health snapshots — but not this entity). It needs a
// migration before it can read real state; do not add more literals here.
func (h *HTTPHandler) CreateMTLSProfile(w http.ResponseWriter, r *http.Request) {
	var req map[string]any
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"mtls_profile_id": "mtls-" + time.Now().Format("20060102150405"),
		"status":          "ACTIVE",
		"created_at":      time.Now().Format(time.RFC3339),
	})
}

// ─────────────────────────────────────────────────────────────────────────────
// §11 — IDD (Integration Design Document) Registry
// ─────────────────────────────────────────────────────────────────────────────

// ListIDDs returns the IDD registry — one IDD per contracted provider integration.
// INT-SEC-001 / §11: No integration is production-ready without a registered, versioned IDD.
// NOTE: this handler still returns a hardcoded sample. No table backs it yet
// (migrations 000009/000010 created connections, interfaces, schema and
// mapping versions, SLA and rate-limit profiles, gateways, AS2 partners,
// mTLS profiles and health snapshots — but not this entity). It needs a
// migration before it can read real state; do not add more literals here.
func (h *HTTPHandler) ListIDDs(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	idds := []map[string]any{
		{
			"idd_id":         "idd-001",
			"tenant_id":      tenantID,
			"idd_reference":  "ZN-INT-IDD-001",
			"title":          "Stripe Payment Gateway Integration",
			"provider_name":  "Stripe",
			"connector_type": "PAYMENT_GATEWAY",
			"idd_version":    "1.0.0",
			"standard_ref":   "ZN-INT-EXT-001 v2.1",
			"schema_version": "sv-001",
			"is_certified":   true,
			"certified_at":   time.Now().Add(-72 * time.Hour).Format(time.RFC3339),
			"status":         "ACTIVE",
		},
		{
			"idd_id":         "idd-002",
			"tenant_id":      tenantID,
			"idd_reference":  "ZN-INT-IDD-002",
			"title":          "GSMA TAP3 / NRTRDE Roaming Clearing Integration",
			"provider_name":  "BICS",
			"connector_type": "ROAMING_CLEARING",
			"idd_version":    "1.0.0",
			"standard_ref":   "ZN-INT-EXT-001 v2.1",
			"schema_version": "sv-002",
			"is_certified":   true,
			"certified_at":   time.Now().Add(-120 * time.Hour).Format(time.RFC3339),
			"status":         "ACTIVE",
		},
		{
			"idd_id":         "idd-003",
			"tenant_id":      tenantID,
			"idd_reference":  "ZN-INT-IDD-003",
			"title":          "Thales SM-DP+ eSIM RSP Consumer Integration",
			"provider_name":  "Thales",
			"connector_type": "ESIM_RSP",
			"idd_version":    "0.9.0",
			"standard_ref":   "ZN-INT-EXT-001 v2.1",
			"schema_version": "",
			"is_certified":   false,
			"certified_at":   nil,
			"status":         "DRAFT",
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"idds": idds, "count": len(idds)})
}
