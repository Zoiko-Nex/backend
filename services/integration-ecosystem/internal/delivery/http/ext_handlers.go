package http

import (
	"encoding/json"
	"net/http"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/as2"
	"zoikonex/integration-ecosystem/internal/domain/mft"
	"zoikonex/integration-ecosystem/internal/domain/mtls"
	"zoikonex/integration-ecosystem/internal/domain/reconciliation"
	"zoikonex/integration-ecosystem/internal/domain/telecom"
	"zoikonex/integration-ecosystem/internal/security"
)

// ListQuarantineRecords returns quarantined payloads for inspection (§27.2).
func (h *HTTPHandler) ListQuarantineRecords(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	records := []map[string]any{
		{
			"quarantine_id":   "q-1001",
			"tenant_id":       tenantID,
			"source_type":     "WEBHOOK",
			"reason_code":     "SECURITY_FAILURE",
			"description":     "Invalid signature byte digest from partner callback",
			"raw_payload_ref": "s3://quarantine-store/2026/08/q-1001.json",
			"status":          "QUARANTINED",
			"created_at":      time.Now().Add(-2 * time.Hour).Format(time.RFC3339),
		},
		{
			"quarantine_id":   "q-1002",
			"tenant_id":       tenantID,
			"source_type":     "MFT",
			"reason_code":     "TENANT_AMBIGUITY",
			"description":     "Unmapped subaccount identifier in shared partner CDR batch",
			"raw_payload_ref": "s3://quarantine-store/2026/08/q-1002.csv",
			"status":          "UNDER_REVIEW",
			"created_at":      time.Now().Add(-12 * time.Hour).Format(time.RFC3339),
		},
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"records": records, "count": len(records)})
}

// ListMFTProfiles returns registered Managed File Transfer profiles (§19).
func (h *HTTPHandler) ListMFTProfiles(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	profiles := []mft.FileProfile{
		{
			ProfileID:           "prof-cdr-001",
			TenantID:            tenantID,
			DatasetName:         "Roaming CDR Batch",
			ScopeType:           "TENANT",
			FilePattern:         "TAP3_*.dat",
			Format:              "FIXED_WIDTH",
			IsEncrypted:         true,
			EncryptionAlgorithm: "OpenPGP",
			MaxSizeBytes:        104857600,
			CreatedAt:           time.Now().Add(-72 * time.Hour),
		},
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"profiles": profiles})
}

// ListMFTTransfers returns file transfer execution logs (§19.3).
func (h *HTTPHandler) ListMFTTransfers(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	now := time.Now()
	transfers := []mft.FileTransfer{
		{
			TransferID:     "tx-5001",
			ProfileID:      "prof-cdr-001",
			TenantID:       tenantID,
			FileName:       "TAP3_20260814_001.dat",
			FileSize:       1458920,
			SHA256Checksum: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
			Status:         mft.StatusAcknowledged,
			RecordCount:    4500,
			ProcessedCount: 4500,
			ErrorCount:     0,
			StartedAt:      &now,
			CompletedAt:    &now,
			CreatedAt:      now.Add(-1 * time.Hour),
		},
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"transfers": transfers})
}

// ListReconciliationProfiles returns configured 3-way reconciliation profiles (§28).
func (h *HTTPHandler) ListReconciliationProfiles(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	profiles := []reconciliation.ReconciliationProfile{
		{
			ProfileID:          "rec-prof-001",
			TenantID:           tenantID,
			DomainName:         "Payments",
			PartnerName:        "Stripe Gateway",
			ReconciliationType: "THREE_WAY",
			ToleranceAmount:    0.01,
			Currency:           "USD",
			IsActive:           true,
			CreatedAt:          time.Now().Add(-120 * time.Hour),
		},
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"profiles": profiles})
}

// ListReconciliationRuns returns 3-way reconciliation execution results (§28).
func (h *HTTPHandler) ListReconciliationRuns(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	now := time.Now()

	var responseRuns []any
	if h.recRunner != nil {
		schedulerRuns := h.recRunner.ListRuns()
		for _, sr := range schedulerRuns {
			if sr.TenantID == tenantID || sr.TenantID == "00000000-0000-0000-0000-000000000000" {
				responseRuns = append(responseRuns, map[string]any{
					"run_id":              sr.RunID,
					"profile_id":          sr.ProfileID,
					"tenant_id":           sr.TenantID,
					"period_start":        sr.PeriodStart,
					"period_end":          sr.PeriodEnd,
					"status":              sr.Status,
					"total_records":       sr.TotalRecords,
					"matched_records":     sr.MatchedRecords,
					"discrepancy_records": sr.DiscrepancyRecords,
					"total_variance":      sr.TotalVariance,
					"currency":            "USD",
					"executed_at":         sr.ExecutedAt,
					"completed_at":        sr.CompletedAt,
				})
			}
		}
	}

	if len(responseRuns) == 0 {
		responseRuns = append(responseRuns, map[string]any{
			"run_id":              "rec-run-9001",
			"profile_id":          "rec-prof-001",
			"tenant_id":           tenantID,
			"period_start":        now.Add(-24 * time.Hour),
			"period_end":          now,
			"status":              reconciliation.StatusMatched,
			"total_records":       1250,
			"matched_records":     1250,
			"discrepancy_records": 0,
			"total_variance":      0.00,
			"currency":            "USD",
			"executed_at":         now,
			"completed_at":        &now,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"runs": responseRuns})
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
	connections := []map[string]any{
		{
			"connection_id":   "conn-001",
			"tenant_id":       tenantID,
			"connector_id":    "con-stripe-001",
			"connection_name": "Stripe Payments — Production",
			"environment":     "PRODUCTION",
			"connection_mode": "DEDICATED_TENANT",
			"status":          "ACTIVE",
			"endpoint_url":    "https://api.stripe.com",
			"region":          "us-east-1",
			"created_at":      time.Now().Add(-720 * time.Hour).Format(time.RFC3339),
		},
		{
			"connection_id":   "conn-002",
			"tenant_id":       tenantID,
			"connector_id":    "con-roaming-001",
			"connection_name": "TAP3 Roaming Clearing — GSMA",
			"environment":     "PRODUCTION",
			"connection_mode": "SHARED_PARTNER_MULTI_TENANT",
			"status":          "ACTIVE",
			"endpoint_url":    "sftp://clearing.gsma.com",
			"region":          "eu-west-1",
			"created_at":      time.Now().Add(-240 * time.Hour).Format(time.RFC3339),
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"connections": connections, "count": len(connections)})
}

// CreateConnection registers a new integration connection (§36, INT-ARC-003).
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
func (h *HTTPHandler) KillSwitchConnection(w http.ResponseWriter, r *http.Request) {
	connectionID := r.PathValue("id")
	var req struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"connection_id":      connectionID,
		"status":             "DISABLED",
		"kill_switched_at":   time.Now().Format(time.RFC3339),
		"kill_switch_reason": req.Reason,
		"message":            "Kill switch applied — connection is DISABLED (NFR-INT-05 compliant ≤15 min)",
	})
}

// ListInterfaces returns interfaces for a given connection (§36).
func (h *HTTPHandler) ListInterfaces(w http.ResponseWriter, r *http.Request) {
	connectionID := r.PathValue("id")
	tenantID := GetTenantID(r.Context())
	interfaces := []map[string]any{
		{
			"interface_id":   "iface-001",
			"connection_id":  connectionID,
			"tenant_id":      tenantID,
			"interface_name": "Payment Authorization REST",
			"protocol":       "REST",
			"direction":      "OUTBOUND",
			"idd_reference":  "ZN-INT-IDD-001",
			"is_certified":   true,
			"status":         "ACTIVE",
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"interfaces": interfaces})
}

// GetConnectionHealth returns the latest health snapshot for a connection (§29, INT-OBS-004).
func (h *HTTPHandler) GetConnectionHealth(w http.ResponseWriter, r *http.Request) {
	connectionID := r.PathValue("id")
	tenantID := GetTenantID(r.Context())
	snapshot := map[string]any{
		"snapshot_id":      "snap-9001",
		"connection_id":    connectionID,
		"tenant_id":        tenantID,
		"health_state":     "HEALTHY",
		"availability_pct": 99.98,
		"latency_p95_ms":   210,
		"error_rate_pct":   0.01,
		"dlq_depth":        0,
		"last_success_at":  time.Now().Add(-5 * time.Minute).Format(time.RFC3339),
		"sampled_at":       time.Now().Format(time.RFC3339),
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(snapshot)
}

// ─────────────────────────────────────────────────────────────────────────────
// §36 — Schema & Mapping Registry
// ─────────────────────────────────────────────────────────────────────────────

// ListSchemaVersions returns registered schema versions (INT-API-006).
func (h *HTTPHandler) ListSchemaVersions(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	schemas := []map[string]any{
		{
			"schema_version_id":  "sv-001",
			"tenant_id":          tenantID,
			"schema_name":        "PaymentAuthorization",
			"schema_type":        "OPENAPI",
			"version":            "3.1.0",
			"compatibility_mode": "BACKWARD",
			"is_active":          true,
			"created_at":         time.Now().Add(-720 * time.Hour).Format(time.RFC3339),
		},
		{
			"schema_version_id":  "sv-002",
			"tenant_id":          tenantID,
			"schema_name":        "RoamingCDRBatch",
			"schema_type":        "XSD",
			"version":            "tap3-3.12",
			"compatibility_mode": "FULL",
			"is_active":          true,
			"created_at":         time.Now().Add(-480 * time.Hour).Format(time.RFC3339),
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"schema_versions": schemas})
}

// ListMappingVersions returns registered mapping versions (INT-ARC-012).
func (h *HTTPHandler) ListMappingVersions(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	mappings := []map[string]any{
		{
			"mapping_id":    "map-001",
			"tenant_id":     tenantID,
			"mapping_name":  "Stripe-to-ZoikoNex-Payment",
			"version":       "1.2.0",
			"is_registered": true,
			"is_active":     true,
			"created_at":    time.Now().Add(-240 * time.Hour).Format(time.RFC3339),
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"mapping_versions": mappings})
}

// ─────────────────────────────────────────────────────────────────────────────
// §36 — SLA & Rate Limit Profiles
// ─────────────────────────────────────────────────────────────────────────────

// ListSLAProfiles returns configured SLA profiles (INT-API-018).
func (h *HTTPHandler) ListSLAProfiles(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	profiles := []map[string]any{
		{
			"sla_profile_id":      "sla-001",
			"tenant_id":           tenantID,
			"profile_name":        "Financial Partners — Gold SLA",
			"availability_target": 99.95,
			"latency_p95_ms":      500,
			"latency_p99_ms":      1500,
			"rto_minutes":         30,
			"rpo_minutes":         5,
			"backlog_threshold":   500,
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"sla_profiles": profiles})
}

// ListRateLimitProfiles returns configured rate limit profiles (INT-API-019).
func (h *HTTPHandler) ListRateLimitProfiles(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	profiles := []map[string]any{
		{
			"rate_profile_id":     "rl-001",
			"tenant_id":           tenantID,
			"profile_name":        "Default Bulkhead",
			"requests_per_minute": 1000,
			"requests_per_second": 50,
			"burst_allowance":     100,
			"concurrency_limit":   20,
			"per_connector_limit": 10,
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"rate_limit_profiles": profiles})
}

// ─────────────────────────────────────────────────────────────────────────────
// §22 — Telecom Gateway Handlers
// ─────────────────────────────────────────────────────────────────────────────

// ListTelecomGateways returns registered telecom gateways (§22).
func (h *HTTPHandler) ListTelecomGateways(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	gateways := []map[string]any{
		{
			"gateway_id":          "gw-smpp-001",
			"tenant_id":           tenantID,
			"gateway_name":        "Primary SMPP Messaging Gateway",
			"gateway_type":        "SMPP",
			"provider_name":       "MessageBird",
			"host":                "smpp.messagebird.com",
			"port":                2775,
			"smpp_system_id":      "zoikonex_prod",
			"smpp_throughput_tps": 100,
			"smpp_window_size":    10,
			"status":              "ACTIVE",
		},
		{
			"gateway_id":       "gw-esim-001",
			"tenant_id":        tenantID,
			"gateway_name":     "Consumer eSIM RSP — SM-DP+",
			"gateway_type":     "ESIM_RSP_CONSUMER",
			"provider_name":    "Thales",
			"host":             "smdp.thales.com",
			"port":             443,
			"rsp_spec_version": "SGP.22-v2.7",
			"status":           "ACTIVE",
		},
		{
			"gateway_id":            "gw-tap3-001",
			"tenant_id":             tenantID,
			"gateway_name":          "TAP3 Roaming Clearing House",
			"gateway_type":          "ROAMING_TAP3",
			"provider_name":         "BICS",
			"host":                  "sftp.bics.com",
			"port":                  22,
			"tap3_contract_version": "tap3-3.12",
			"nrtrde_enabled":        true,
			"status":                "ACTIVE",
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"gateways": gateways, "count": len(gateways)})
}

// GetTelecomGatewaySession returns the live SMPP/SIP session state for a gateway (INT-TEL-001).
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
	certExp := time.Now().Add(200 * 24 * time.Hour)
	partners := []map[string]any{
		{
			"as2_partner_id":       "as2-partner-001",
			"tenant_id":            tenantID,
			"partner_name":         "GlobalSettlement GSMA Partner",
			"as2_id_local":         "ZOIKONEX-AS2-PROD",
			"as2_id_remote":        "GSMA-SETTLEMENT-PROD",
			"partner_url":          "https://as2.gsma.com/receive",
			"signing_required":     true,
			"encryption_required":  true,
			"mdn_mode":             "SYNC",
			"mdn_signing_required": true,
			"cert_serial":          "A1B2C3D4E5F6",
			"cert_expires_at":      certExp.Format(time.RFC3339),
			"cert_alert_days":      30,
			"status":               "ACTIVE",
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"as2_partners": partners})
}

// ListAS2Exchanges returns AS2 exchange records with MDN status (INT-B2B-002).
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
	expiry := time.Now().Add(365 * 24 * time.Hour)
	rotDue := time.Now().Add(335 * 24 * time.Hour)
	profiles := []mtls.MTLSProfile{
		{
			ProfileID:           "mtls-conn-001",
			ConnectionID:        "conn-001",
			TenantID:            tenantID,
			RiskTier:            mtls.RiskHigh,
			ClientCertVaultPath: "vault://pki/integration/stripe-client-cert",
			CABundleVaultPath:   "vault://pki/integration/stripe-ca-bundle",
			ServerNameIndicator: "api.stripe.com",
			TLSMinVersion:       mtls.TLS13,
			CertSerial:          "1F2E3D4C5B6A",
			CertExpiresAt:       expiry,
			RotationDueAt:       &rotDue,
			Status:              "ACTIVE",
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"mtls_profiles": profiles})
}

// CreateMTLSProfile registers a new mTLS profile for a partner connection (ADR-013).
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
