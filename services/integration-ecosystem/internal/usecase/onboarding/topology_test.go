package onboarding_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	domconn "zoikonex/integration-ecosystem/internal/domain/connector"
	domonb "zoikonex/integration-ecosystem/internal/domain/onboarding"
	onboardingUC "zoikonex/integration-ecosystem/internal/usecase/onboarding"
)

func TestDeclareTopology(t *testing.T) {
	ctx := context.Background()
	setup := func(status string) (*stack, string) {
		s, id := newStack(t, ""), nextID()
		s.connectors.byID[id] = &domconn.Connector{ConnectorID: id, TenantID: tenantID, ConnectorType: "PAYMENT_GATEWAY", Status: status, ContractingEntity: "Old entity"}
		return s, id
	}

	t.Run("sets fields, keeps absent ones and records who changed what", func(t *testing.T) {
		s, id := setup(domconn.StatusSandbox)
		got, err := s.onboardingUC.DeclareTopology(ctx, id, onboardingUC.Topology{TenancyMode: "tenant_managed", RegulatedRole: "none \"as\tgiven\""}, makerID)
		if err != nil {
			t.Fatal(err)
		}
		if got.TenancyMode != "TENANT_MANAGED" || got.ContractingEntity != "Old entity" || got.Status != domconn.StatusSandbox {
			t.Fatalf("unexpected connector: %+v", got)
		}
		last := s.outbox.events[len(s.outbox.events)-1]
		var ev map[string]string
		if err := json.Unmarshal([]byte(last.PayloadJSON), &ev); err != nil {
			t.Fatalf("event is not JSON: %v", err)
		}
		if ev["changed_by"] != makerID || ev["tenancy_mode_to"] != "TENANT_MANAGED" || ev["regulated_role_to"] != "none \"as\tgiven\"" {
			t.Fatalf("event does not record the change: %v", ev)
		}
		if _, ok := ev["contracting_entity_to"]; ok {
			t.Error("an unchanged field was recorded as changed")
		}
	})

	for _, status := range []string{domconn.StatusCertified, domconn.StatusActive, domconn.StatusSuspended, domconn.StatusRetired} {
		t.Run("refused when "+status, func(t *testing.T) {
			s, id := setup(status)
			if _, err := s.onboardingUC.DeclareTopology(ctx, id, onboardingUC.Topology{TenancyMode: "TENANT_MANAGED"}, makerID); !errors.Is(err, onboardingUC.ErrTopologyLocked) {
				t.Fatalf("got %v", err)
			}
		})
	}

	for _, tc := range []struct {
		env, state string
		want       error
	}{
		{domonb.EnvProduction, domonb.ActDraft, onboardingUC.ErrTopologyUnderApproval},
		{domonb.EnvProduction, domonb.ActApproved, onboardingUC.ErrTopologyUnderApproval},
		{domonb.EnvProduction, domonb.ActWithdrawn, nil},
		{domonb.EnvSandbox, domonb.ActDraft, nil},
	} {
		t.Run(tc.env+" request "+tc.state, func(t *testing.T) {
			s, id := setup(domconn.StatusSandbox)
			s.activations.byID["a"] = &domonb.Activation{ActivationID: "a", ConnectorID: id, Environment: tc.env, State: tc.state}
			if _, err := s.onboardingUC.DeclareTopology(ctx, id, onboardingUC.Topology{TenancyMode: "TENANT_MANAGED"}, makerID); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}

	t.Run("refuses a bad value, pooled receipts, no change and an unknown connector", func(t *testing.T) {
		s, id := setup(domconn.StatusSandbox)
		for want, topo := range map[error]onboardingUC.Topology{
			domconn.ErrInvalidTenancyMode:     {TenancyMode: "SOMETHING"},
			domconn.ErrPooledTenantReceipts:   {TenancyMode: "ZOIKO_MANAGED", MerchantOrPayeeRole: "ZOIKO"},
			onboardingUC.ErrTopologyUnchanged: {ContractingEntity: "Old entity"},
		} {
			s.connectors.byID[id] = &domconn.Connector{ConnectorID: id, TenantID: tenantID, ConnectorType: "PAYMENT_GATEWAY", Status: domconn.StatusSandbox, ContractingEntity: "Old entity"}
			if _, err := s.onboardingUC.DeclareTopology(ctx, id, topo, makerID); !errors.Is(err, want) {
				t.Errorf("got %v, want %v", err, want)
			}
		}
		if _, err := s.onboardingUC.DeclareTopology(ctx, nextID(), onboardingUC.Topology{TenancyMode: "TENANT_MANAGED"}, makerID); !errors.Is(err, onboardingUC.ErrConnectorNotFound) {
			t.Errorf("unknown connector: got %v", err)
		}
	})
}
