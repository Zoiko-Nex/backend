package http

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/delivery/http/mapper"
	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/dlq"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	"zoikonex/integration-ecosystem/internal/domain/onboarding"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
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

	// 3. Activations, operations, invocations and result codes: each domain
	// record carries scoping and correlation the wire must not.
	registryWire, _ := json.Marshal([]any{
		mapper.MapActivation(&onboarding.Activation{ActivationID: "a", TenantID: "forbidden_tenant", CorrelationID: "forbidden_correlation",
			Approvals: []onboarding.Approval{{ApprovalID: "ap", TenantID: "forbidden_tenant"}}}),
		mapper.MapOperations([]capability.Operation{{OperationID: "o", TenantID: "forbidden_tenant", CorrelationID: "forbidden_correlation"}}),
		mapper.MapInvocations([]invocation.Record{{InvocationID: "i", TenantID: "forbidden_tenant", BrandID: "forbidden_brand",
			DataResidencyRegion: "forbidden_region", RequestURL: "forbidden_url", IdempotencyKey: "forbidden_key", CorrelationID: "forbidden_correlation"}}),
		mapper.MapResultCodes([]resultcode.Entry{{ResultCodeID: "rc", TenantID: "forbidden_tenant"}}),
	})

	// 4. Combined scan logic
	auditWire := string(connectorWire) + string(dlqWire) + string(registryWire)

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
		"request_url",
		"idempotency_key",
	}

	for _, field := range denylist {
		if strings.Contains(auditWire, field) {
			t.Errorf("SECURITY VIOLATION (ZN-ADR-018): internal field '%s' detected in public Integration API wire: %s", field, auditWire)
		}
	}
}

// TestGuardrailWireDenylist — the guardrail registries hold subscriber HMACs and
// sit next to tenant and brand scoping; none of it may reach the wire.
func TestGuardrailWireDenylist(t *testing.T) {
	now := time.Now()
	wire, _ := json.Marshal([]any{
		mapper.MapTestSubscriber(guardrail.TestSubscriber{TestSubscriberID: "ts", ConnectorID: "forbidden_connector",
			IdentifierType: guardrail.IdentifierMSISDN, Last4: "0100", Label: "UAT SIM", CreatedAt: now}),
		mapper.MapRatePolicy(guardrail.RatePolicy{RatePolicyID: "rp", ConnectorID: "forbidden_connector", PolicyName: "p"}),
		mapper.MapBrandAuthorization(guardrail.BrandAuthorization{BrandAuthorizationID: "ba", ConnectorID: "forbidden_connector",
			BrandID: "sub-brand", AuthorizedOn: now}),
	})
	for _, field := range []string{"forbidden", "tenant_id", "brand_id", "hmac", "data_residency_region"} {
		if strings.Contains(string(wire), field) {
			t.Errorf("SECURITY VIOLATION (ZN-ADR-018): %q in guardrail wire: %s", field, wire)
		}
	}
}
