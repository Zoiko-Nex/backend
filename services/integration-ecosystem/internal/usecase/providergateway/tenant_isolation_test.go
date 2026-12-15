package providergateway

// Issue #71: two tenants, each with a Nexus (provisioning) connector and a
// fixed-broadband connector, and the same brand id. Every gateway read
// resolves only the caller's own connector for the capability, binds the
// adapter to that connector, and hands the invocation the caller's tenant; a
// tenant with no connector reaches no provider. The BT Wholesale adapter
// itself is exercised per tenant end to end in
// internal/adapter/btwholesale/flow_test.go
// (TestEachTenantUsesItsOwnConnectorAndConfiguration); here the broadband slot
// uses the gateway's stub adapter, because routing does not depend on the
// provider. No provider is called.

import (
	"context"
	"io"
	"log/slog"
	"testing"

	nexusadapter "zoikonex/integration-ecosystem/internal/adapter/nexus"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
)

// tenantRecordingInvoker records the connector and the tenant the gateway
// invoked with.
type tenantRecordingInvoker struct {
	calls  []invocationUC.Request
	tenant []string
	result *invocationUC.Result
}

func (f *tenantRecordingInvoker) Invoke(ctx context.Context, req invocationUC.Request) (*invocationUC.Result, error) {
	f.calls = append(f.calls, req)
	f.tenant = append(f.tenant, postgres.GetTenantID(ctx))
	return f.result, nil
}

func (f *tenantRecordingInvoker) ListInvocations(context.Context, string, int) ([]invocation.Record, error) {
	return nil, nil
}

func TestTwoTenantsWithNexusAndBroadbandOnlyReachTheirOwnConnectors(t *testing.T) {
	const sharedBrand = "cccccccc-cccc-cccc-cccc-cccccccccccc"
	tenantC := "dddddddd-dddd-dddd-dddd-dddddddddddd" // no connectors at all

	conn := func(id, tenant, capability, provider string) connector.Connector {
		return connector.Connector{ConnectorID: id, TenantID: tenant, BrandID: sharedBrand,
			ConnectorName: provider + "-" + id, ConnectorType: capability, ProviderName: provider,
			Status: connector.StatusActive}
	}
	rows := []connector.Connector{
		conn("nexus-a", tenantA, string(pc.CapabilityProvisioning), "nexus"),
		conn("bb-a", tenantA, string(pc.CapabilityFixedBroadband), "stub-wholesale"),
		conn("nexus-b", tenantB, string(pc.CapabilityProvisioning), "nexus"),
		conn("bb-b", tenantB, string(pc.CapabilityFixedBroadband), "stub-wholesale"),
	}
	// Each tenant registered its own status translation on its own connector.
	statuses := map[string]map[string]map[string]string{
		tenantA: {"nexus-a": {"A": "ACTIVE"}},
		tenantB: {"nexus-b": {"A": "SUSPENDED"}},
	}

	newGateway := func() (Usecase, *tenantRecordingInvoker, *[]string) {
		inv := &tenantRecordingInvoker{result: interpreted(subscriberBody, "SUCCESS", "100", "")}
		var bound []string
		registry := pc.NewRegistry()
		if err := registry.Register(nexusadapter.NewRegistered(func(connectorID string) nexusadapter.PlanMapper {
			bound = append(bound, connectorID)
			return &fakeMappings{connectorID: connectorID, statuses: statuses}
		})); err != nil {
			t.Fatal(err)
		}
		if err := registry.Register(&stubBroadbandAdapter{}); err != nil {
			t.Fatal(err)
		}
		return NewUsecase(&fakeConnectors{rows: rows}, registry, inv, slog.New(slog.NewTextHandler(io.Discard, nil))), inv, &bound
	}

	for _, tc := range []struct {
		tenant, nexus, broadband string
		state                    pc.ServiceState
	}{
		{tenantA, "nexus-a", "bb-a", pc.ServiceActive},
		{tenantB, "nexus-b", "bb-b", pc.ServiceSuspended},
	} {
		gw, inv, bound := newGateway()
		ctx := ctxFor(tc.tenant)

		res, err := gw.GetSubscriber(ctx, subscriberReq())
		if err != nil {
			t.Fatalf("tenant %s subscriber lookup: %v", tc.tenant, err)
		}
		if got := res.Response.(*pc.SubscriberGetResponse).State; got != tc.state {
			t.Fatalf("tenant %s read state %s, want %s from its own mapping", tc.tenant, got, tc.state)
		}
		if _, err := broadband(t, gw).SearchAddresses(ctx, &pc.AddressSearchRequest{Postcode: "ZZ1 1ZZ"}); err != nil {
			t.Fatalf("tenant %s broadband read: %v", tc.tenant, err)
		}

		if len(inv.calls) != 2 || inv.calls[0].ConnectorID != tc.nexus || inv.calls[1].ConnectorID != tc.broadband {
			t.Fatalf("tenant %s invoked %+v, want only its own %s and %s", tc.tenant, inv.calls, tc.nexus, tc.broadband)
		}
		for i, got := range inv.tenant {
			if got != tc.tenant {
				t.Fatalf("tenant %s call %d was invoked as tenant %q", tc.tenant, i, got)
			}
		}
		if len(*bound) != 1 || (*bound)[0] != tc.nexus {
			t.Fatalf("tenant %s bound the Nexus adapter to %v, want only %s", tc.tenant, *bound, tc.nexus)
		}
	}

	// A tenant with no connector for either capability reaches no provider,
	// even with the same brand as both tenants' connectors.
	gw, inv, _ := newGateway()
	ctxC := context.WithValue(ctxFor(tenantC), postgres.BrandIDKey, sharedBrand)
	if _, err := gw.GetSubscriber(ctxC, subscriberReq()); err == nil {
		t.Fatal("a tenant with no Nexus connector was served")
	}
	if _, err := broadband(t, gw).SearchAddresses(ctxC, &pc.AddressSearchRequest{Postcode: "ZZ1 1ZZ"}); err == nil {
		t.Fatal("a tenant with no broadband connector was served")
	}
	if len(inv.calls) != 0 {
		t.Fatalf("a tenant with no connectors reached %+v", inv.calls)
	}
}

func broadband(t *testing.T, gw Usecase) Broadband {
	t.Helper()
	b, ok := AsBroadband(gw)
	if !ok {
		t.Fatal("the gateway has no broadband port")
	}
	return b
}
