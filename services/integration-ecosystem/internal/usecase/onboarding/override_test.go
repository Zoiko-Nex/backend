package onboarding_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	domconn "zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	domonb "zoikonex/integration-ecosystem/internal/domain/onboarding"
	capabilityUC "zoikonex/integration-ecosystem/internal/usecase/capability"
	connectorUC "zoikonex/integration-ecosystem/internal/usecase/connector"
	onboardingUC "zoikonex/integration-ecosystem/internal/usecase/onboarding"
)

const overrideReason = "Dev environment, single operator: run by the super-admin"

// openSoloRequest registers a connector and opens a PRODUCTION activation
// request as makerID, ready for qualification.
func openSoloRequest(t *testing.T) (*stack, *domonb.Activation, []string) {
	t.Helper()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	t.Cleanup(provider.Close)
	s := newStack(t, provider.URL)
	ctx := context.Background()
	connectorID := nextID()
	if err := s.connectorUC.RegisterConnector(ctx, connectorUC.RegisterConnectorRequest{
		ConnectorID: connectorID, TenantID: tenantID,
		ConnectorName: "Solo run", ProviderName: "stripe", ConnectorType: "PAYMENT_GATEWAY", AuthType: "API_KEY",
		VaultCredentialPath: "zoikonex/pending/stripe", BaseURL: provider.URL, TimeoutMs: 8000, RateLimitPerMinute: 100,
		TenancyMode: "TENANT_MANAGED", ContractingEntity: "GoLite Mobile Inc", CredentialScope: "TENANT",
		FundsFlowMode: "direct-to-tenant", MerchantOrPayeeRole: "TENANT", RegulatedRole: "none — tenant is merchant of record",
		DataProcessingRole: "PROCESSOR", RevenuePresentation: "N-A", ArrangementVersion: "ARR-2026-014",
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if _, err := s.onboardingUC.SubmitCredential(ctx, onboardingUC.SubmitCredentialRequest{
		ConnectorID: connectorID, Environment: "PRODUCTION", CredentialType: "API_KEY",
		Material: domcred.Material{Value: "sk_test_solo_123456789"}, SubmittedBy: makerID,
	}); err != nil {
		t.Fatalf("credential: %v", err)
	}
	op, err := s.capabilityUC.Register(ctx, capabilityUC.RegisterRequest{
		ConnectorID: connectorID, OperationName: "charge_card", HTTPMethod: "POST", PathTemplate: "/v1/payment_intents",
	})
	if err != nil {
		t.Fatalf("operation: %v", err)
	}
	for _, st := range []string{capability.CertSandboxPassed, capability.CertCertified} {
		if _, err := s.capabilityUC.Certify(ctx, op.OperationID, st, approverID, "tested against the fake provider"); err != nil {
			t.Fatalf("certify %s: %v", st, err)
		}
	}
	act, err := s.onboardingUC.RequestActivation(ctx, connectorID, "PRODUCTION", "adapter-v1", makerID, "corr-solo")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	required, err := s.onboardingUC.RequiredApprovals(ctx, connectorID)
	if err != nil {
		t.Fatal(err)
	}
	return s, act, required
}

// A super-admin with a reason runs every stage alone; each stage records the
// reason, and the connector goes live exactly as with separate people.
func TestSuperAdminOverrideRunsEveryStageAlone(t *testing.T) {
	s, act, required := openSoloRequest(t)
	plain := context.Background()

	// Without an override the rules still hold.
	if _, err := s.onboardingUC.RecordQualification(plain, act.ActivationID, "qual-v1", "sha256:abc", true, makerID); !errors.Is(err, onboardingUC.ErrQualificationRecorder) {
		t.Fatalf("maker qualification without override: %v", err)
	}

	ctx, err := onboardingUC.WithSoloOverride(plain, overrideReason)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.onboardingUC.RecordQualification(ctx, act.ActivationID, "qual-v1", "sha256:abc", true, makerID)
	if err != nil {
		t.Fatalf("qualification: %v", err)
	}
	if got.QualificationOverride != overrideReason {
		t.Fatalf("qualification override %q", got.QualificationOverride)
	}
	for _, role := range required {
		if _, err := s.onboardingUC.Approve(ctx, act.ActivationID, role, makerID, "APPROVED", "ok"); err != nil {
			t.Fatalf("approve %s: %v", role, err)
		}
	}
	final, err := s.onboardingUC.Activate(ctx, act.ActivationID, makerID)
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	if final.State != domonb.ActActivated || final.CheckerOverride != overrideReason {
		t.Fatalf("state %s, checker override %q", final.State, final.CheckerOverride)
	}
	for _, ap := range final.Approvals {
		if ap.Override != overrideReason {
			t.Errorf("%s approval override %q", ap.ApprovalRole, ap.Override)
		}
	}
	conn, _ := s.connectors.GetByID(plain, act.ConnectorID)
	if conn.Status != domconn.StatusActive {
		t.Fatalf("connector %s", conn.Status)
	}
}

// The override lifts the identity rules only: a role is still decided once,
// and an independent signature does not record the reason.
func TestSuperAdminOverrideKeepsOtherRules(t *testing.T) {
	s, act, required := openSoloRequest(t)
	ctx, _ := onboardingUC.WithSoloOverride(context.Background(), overrideReason)

	if _, err := s.onboardingUC.Approve(ctx, act.ActivationID, required[0], makerID, "APPROVED", ""); !errors.Is(err, domonb.ErrQualificationNeeded) {
		t.Fatalf("approval before qualification: %v", err)
	}
	if _, err := s.onboardingUC.RecordQualification(ctx, act.ActivationID, "qual-v1", "sha256:abc", true, qualifierID); err != nil {
		t.Fatal(err)
	}
	got, err := s.onboardingUC.Approve(ctx, act.ActivationID, required[0], approverFor(required[0]), "APPROVED", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.QualificationOverride != "" || got.Approvals[0].Override != "" {
		t.Fatalf("independent steps recorded an override: %q %q", got.QualificationOverride, got.Approvals[0].Override)
	}
	if _, err := s.onboardingUC.Approve(ctx, act.ActivationID, required[0], makerID, "REJECTED", ""); !errors.Is(err, domonb.ErrRoleAlreadyDecided) {
		t.Fatalf("re-deciding a role: %v", err)
	}
	if _, err := s.onboardingUC.Activate(ctx, act.ActivationID, makerID); !errors.Is(err, domonb.ErrApprovalsIncomplete) {
		t.Fatalf("activation with approvals missing: %v", err)
	}
}

func TestSuperAdminOverrideNeedsAReason(t *testing.T) {
	for _, r := range []string{"", "   ", "too short"} {
		if _, err := onboardingUC.WithSoloOverride(context.Background(), r); !errors.Is(err, onboardingUC.ErrOverrideReason) {
			t.Errorf("reason %q: %v", r, err)
		}
	}
}
