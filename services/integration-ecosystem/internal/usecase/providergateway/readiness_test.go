package providergateway

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	nexusadapter "zoikonex/integration-ecosystem/internal/adapter/nexus"
	transateladapter "zoikonex/integration-ecosystem/internal/adapter/transatel"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	dommap "zoikonex/integration-ecosystem/internal/domain/mapping"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// Issue #230 deployment gate: activation readiness. Synthetic values only.

const readinessVaultPath = "zoikonex/connectors/synthetic-readiness"

// recordingReadiness is a credential-store checker that records the path it
// was asked about and answers a fixed result.
type recordingReadiness struct {
	answer domcred.StoreReadiness
	paths  []string
}

func (r *recordingReadiness) CheckReadiness(_ context.Context, path string) domcred.StoreReadiness {
	r.paths = append(r.paths, path)
	return r.answer
}

func storeOK() domcred.StoreReadiness {
	ok := domcred.StoreCheck{Status: domcred.CheckOK}
	return domcred.StoreReadiness{Backend: domcred.BackendVault, Token: ok, Permission: ok, Secret: ok}
}

// stubAdapter is a provisioning adapter whose declared capabilities a test
// chooses.
type stubAdapter struct {
	provider string
	ops      []pc.Operation
}

func (s stubAdapter) Provider() string           { return s.provider }
func (s stubAdapter) Capability() pc.Capability  { return pc.CapabilityProvisioning }
func (s stubAdapter) APIVersion() string         { return "test" }
func (s stubAdapter) Operations() []pc.Operation { return s.ops }
func (s stubAdapter) Parse(context.Context, pc.Operation, int, []byte) (any, error) {
	return nil, errors.New("not used")
}
func (s stubAdapter) Build(context.Context, pc.Operation, any) (*pc.ProviderCall, error) {
	return nil, errors.New("readiness must never build a provider call")
}

// resolvingAdapter resolves references but declares nothing.
type resolvingAdapter struct{ stubAdapter }

func (resolvingAdapter) ResolveSIMActivation(context.Context, string, string) (*pc.SIMActivationResolution, error) {
	return &pc.SIMActivationResolution{BillingCodeProductSpecific: true}, nil
}

// declaringAdapter resolves and declares an arbitrary value.
type declaringAdapter struct {
	resolvingAdapter
	declared string
}

func (d declaringAdapter) ExpectedCodeVerification() string { return d.declared }

type readinessHarness struct {
	gw      Usecase
	invoker *scriptedInvoker
	store   *recordingReadiness
	logs    *bytes.Buffer
}

func newReadinessHarness(t *testing.T, rows []connector.Connector, adapters ...pc.Adapter) *readinessHarness {
	t.Helper()
	registry := pc.NewRegistry()
	for _, a := range adapters {
		if err := registry.Register(a); err != nil {
			t.Fatal(err)
		}
	}
	h := &readinessHarness{invoker: &scriptedInvoker{}, store: &recordingReadiness{answer: storeOK()}, logs: &bytes.Buffer{}}
	h.gw = NewUsecase(&fakeConnectors{rows: rows}, registry, h.invoker,
		slog.New(slog.NewTextHandler(h.logs, nil)), WithCredentialReadiness(h.store))
	return h
}

func readinessConnector(provider string) connector.Connector {
	c := nexusConnector(connZM, tenantZM, connector.StatusActive, "")
	c.ProviderName = provider
	c.VaultCredentialPath = readinessVaultPath
	return c
}

func nexusRegistered() pc.Adapter {
	return nexusadapter.NewRegistered(func(connectorID string) nexusadapter.PlanMapper {
		return &activationMappings{fakeMappings: fakeMappings{connectorID: connectorID}}
	})
}

func (h *readinessHarness) assertReadOnly(t *testing.T) {
	t.Helper()
	if len(h.invoker.gotRequests) != 0 {
		t.Errorf("readiness reached the invocation gateway %d time(s); it must never send or record a call", len(h.invoker.gotRequests))
	}
}

func TestReadinessNexusIsReadyAndChecksTheActivationCredentialPath(t *testing.T) {
	h := newReadinessHarness(t, []connector.Connector{readinessConnector("nexus")}, nexusRegistered())
	got, err := h.gw.SIMActivationReadiness(ctxFor(tenantZM))
	if err != nil {
		t.Fatal(err)
	}
	if !got.Ready || got.Connector != pc.ReadinessConnectorOK || got.Adapter != pc.ReadinessAdapterOK ||
		got.Activation != pc.ActivationSupported || got.Provider != "nexus" {
		t.Fatalf("readiness = %+v; want ready, OK, OK, SUPPORTED, nexus", got)
	}
	if len(h.store.paths) != 1 || h.store.paths[0] != readinessVaultPath {
		t.Errorf("credential store asked about %v; want exactly the connector's activation path", h.store.paths)
	}
	h.assertReadOnly(t)
	if strings.Contains(h.logs.String(), readinessVaultPath) {
		t.Error("the readiness log line names the credential path")
	}
}

func TestReadinessTransatelIsBillingUnverifiableAndNotReady(t *testing.T) {
	adapter := transateladapter.New(transatelMappings{dommap.KindPlan: {}})
	h := newReadinessHarness(t, []connector.Connector{readinessConnector(transateladapter.ProviderName)}, adapter)
	got, err := h.gw.SIMActivationReadiness(ctxFor(tenantZM))
	if err != nil {
		t.Fatal(err)
	}
	if got.Ready || got.Activation != pc.ActivationBillingCodeUnverifiable || got.Connector != pc.ReadinessConnectorOK {
		t.Fatalf("readiness = %+v; want not ready, BILLING_CODE_UNVERIFIABLE", got)
	}
	// The credential store is still reported for a brand that cannot activate.
	if got.CredentialStore.Token.Status != domcred.CheckOK || len(h.store.paths) != 1 {
		t.Errorf("credential store not checked for an unsupported provider: %+v", got.CredentialStore)
	}
	h.assertReadOnly(t)
}

// The adapters' declarations must agree with what their resolution reports.
func TestDeclaredVerificationAgreesWithResolution(t *testing.T) {
	nx := nexusadapter.New(&activationMappings{plans: map[string]string{"p": "P1"}, billing: map[string]string{"b": "B1"}})
	res, err := nx.ResolveSIMActivation(context.Background(), "p", "b")
	if err != nil || !res.BillingCodeProductSpecific || nx.ExpectedCodeVerification() != pc.ActivationSupported {
		t.Errorf("nexus: resolution %+v (%v) vs declaration %q", res, err, nx.ExpectedCodeVerification())
	}
	tr := transateladapter.New(transatelMappings{dommap.KindPlan: {"p": "Bundle"}}).ForConnector(connZM)
	res, err = tr.(pc.SIMActivationResolver).ResolveSIMActivation(context.Background(), "p", "")
	decl := tr.(pc.ExpectedCodeVerifier).ExpectedCodeVerification()
	if err != nil || res.BillingCodeProductSpecific || decl != pc.ActivationBillingCodeUnverifiable {
		t.Errorf("transatel: resolution %+v (%v) vs declaration %q", res, err, decl)
	}
}

func TestReadinessClassifiesEachAdapterCapability(t *testing.T) {
	activate := []pc.Operation{pc.OpSIMActivate}
	cases := []struct {
		name    string
		adapter pc.Adapter
		want    string
	}{
		{"no SIM activation", stubAdapter{provider: "stubprov", ops: []pc.Operation{pc.OpSubscriberGet}}, pc.ActivationUnsupported},
		{"activates but cannot resolve", stubAdapter{provider: "stubprov", ops: activate}, pc.ActivationCodeVerificationUnsupported},
		{"resolves but declares nothing", resolvingAdapter{stubAdapter{provider: "stubprov", ops: activate}}, pc.ActivationVerificationUndeclared},
		{"declares an unknown value", declaringAdapter{resolvingAdapter{stubAdapter{provider: "stubprov", ops: activate}}, "MAYBE"}, pc.ActivationVerificationUndeclared},
		{"declares supported", declaringAdapter{resolvingAdapter{stubAdapter{provider: "stubprov", ops: activate}}, pc.ActivationSupported}, pc.ActivationSupported},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newReadinessHarness(t, []connector.Connector{readinessConnector("stubprov")}, tc.adapter)
			got, err := h.gw.SIMActivationReadiness(ctxFor(tenantZM))
			if err != nil {
				t.Fatal(err)
			}
			if got.Activation != tc.want || got.Adapter != pc.ReadinessAdapterOK {
				t.Fatalf("activation = %q, adapter = %q; want %q, OK", got.Activation, got.Adapter, tc.want)
			}
			if got.Ready != (tc.want == pc.ActivationSupported) {
				t.Errorf("ready = %v for %s", got.Ready, tc.want)
			}
			h.assertReadOnly(t)
		})
	}
}

// A missing or misconfigured connector is reported as such, never as a
// provider that does not support activation.
func TestReadinessReportsConnectorAndAdapterFaultsSeparately(t *testing.T) {
	t.Run("no connector", func(t *testing.T) {
		h := newReadinessHarness(t, nil, nexusRegistered())
		got, err := h.gw.SIMActivationReadiness(ctxFor(tenantZM))
		if err != nil {
			t.Fatal(err)
		}
		if got.Ready || got.Connector != pc.ReadinessNoConnector || got.Activation != pc.ReadinessNotChecked ||
			got.CredentialStore.Token.Status != domcred.CheckNotChecked {
			t.Fatalf("readiness = %+v", got)
		}
		if len(h.store.paths) != 0 {
			t.Error("credential store checked without a connector")
		}
	})
	t.Run("ambiguous connectors", func(t *testing.T) {
		a, b := readinessConnector("nexus"), readinessConnector("nexus")
		b.ConnectorID = connDX
		h := newReadinessHarness(t, []connector.Connector{a, b}, nexusRegistered())
		got, _ := h.gw.SIMActivationReadiness(ctxFor(tenantZM))
		if got.Ready || got.Connector != pc.ReadinessAmbiguousConnector || got.Activation != pc.ReadinessNotChecked {
			t.Fatalf("readiness = %+v", got)
		}
	})
	t.Run("repository error", func(t *testing.T) {
		registry := pc.NewRegistry()
		gw := NewUsecase(&fakeConnectors{err: errors.New("synthetic outage")}, registry, &scriptedInvoker{},
			slog.New(slog.NewTextHandler(io.Discard, nil)), WithCredentialReadiness(&recordingReadiness{answer: storeOK()}))
		got, err := gw.SIMActivationReadiness(ctxFor(tenantZM))
		if err != nil || got.Connector != pc.ReadinessConnectorError || got.Ready {
			t.Fatalf("readiness = %+v, %v", got, err)
		}
	})
	t.Run("no adapter for the provider", func(t *testing.T) {
		h := newReadinessHarness(t, []connector.Connector{readinessConnector("unregistered-provider")}, nexusRegistered())
		got, _ := h.gw.SIMActivationReadiness(ctxFor(tenantZM))
		if got.Ready || got.Connector != pc.ReadinessConnectorOK || got.Adapter != pc.ReadinessNoAdapter ||
			got.Activation != pc.ReadinessNotChecked {
			t.Fatalf("readiness = %+v; a missing adapter must not read as an unsupported provider", got)
		}
	})
}

func TestReadinessIsNotReadyWhenTheCredentialStoreFails(t *testing.T) {
	h := newReadinessHarness(t, []connector.Connector{readinessConnector("nexus")}, nexusRegistered())
	h.store.answer = storeOK()
	h.store.answer.Secret = domcred.StoreCheck{Status: domcred.CheckFailed, Reason: domcred.ReasonSecretNotFound}
	got, _ := h.gw.SIMActivationReadiness(ctxFor(tenantZM))
	if got.Ready || got.Activation != pc.ActivationSupported {
		t.Fatalf("readiness = %+v; want SUPPORTED but not ready", got)
	}

	// Without a checker the store is reported as not configured.
	registry := pc.NewRegistry()
	_ = registry.Register(nexusRegistered())
	gw := NewUsecase(&fakeConnectors{rows: []connector.Connector{readinessConnector("nexus")}}, registry,
		&scriptedInvoker{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	got, _ = gw.SIMActivationReadiness(ctxFor(tenantZM))
	if got.Ready || got.CredentialStore.Token.Reason != domcred.ReasonStoreNotConfigured {
		t.Fatalf("readiness without a checker = %+v", got)
	}
}
