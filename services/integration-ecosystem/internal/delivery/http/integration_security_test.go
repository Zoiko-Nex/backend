package http

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/delivery/http/mapper"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/dlq"
)

func TestIntegrationDenylist(t *testing.T) {
	// 1. Audit Connector Redlining (Secret Paths)
	c := &connector.Connector{
		ConnectorID:            "conn_123",
		TenantID:               "forbidden_tenant",
		BrandID:                "forbidden_brand",
		VaultCredentialPath:    "forbidden_vault_path",
		SandboxVaultPath:       "forbidden_sandbox_path",
		WebhookSecretVaultPath: "forbidden_webhook_secret_path",
		CorrelationID:          "forbidden_correlation",
		CreatedAt:              time.Now(),
	}

	connectorWire, _ := json.Marshal(mapper.MapToConnectorResponse(c))

	// 2. Audit DLQ Redlining (Platform Isolation)
	r := &dlq.DLQRecord{
		DLQID:               "dlq_123",
		TenantID:            "forbidden_tenant",
		DataResidencyRegion: "forbidden_region",
		CreatedAt:           time.Now(),
	}

	dlqWire, _ := json.Marshal(mapper.MapToDLQRecordResponse(r))

	// 3. Combined scan logic
	auditWire := string(connectorWire) + string(dlqWire)

	// 4. Mandatory ZN-ADR-018 Denylist Audit
	denylist := []string{
		"forbidden",
		"tenant_id",
		"brand_id",
		"data_residency_region",
		"vault_credential_path",
		"sandbox_vault_path",
		"webhook_secret_vault_path",
		"correlation_id",
	}

	for _, field := range denylist {
		if strings.Contains(auditWire, field) {
			t.Errorf("SECURITY VIOLATION (ZN-ADR-018): internal field '%s' detected in public Integration API wire: %s", field, auditWire)
		}
	}
}
