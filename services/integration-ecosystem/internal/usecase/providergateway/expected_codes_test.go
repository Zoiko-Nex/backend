package providergateway

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	nexusadapter "zoikonex/integration-ecosystem/internal/adapter/nexus"
	transateladapter "zoikonex/integration-ecosystem/internal/adapter/transatel"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	dommap "zoikonex/integration-ecosystem/internal/domain/mapping"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// Issue #230: the read-only activation-mapping validation and the dispatch-time
// comparison of expected provider codes. Synthetic values only.

// mutableMappings lets a test change a connector's registered values between
// the validation and the activation, as a mapping change would.
type mutableMappings struct {
	activationMappings
}

type expectedHarness struct {
	gw      Usecase
	invoker *scriptedInvoker
	plans   map[string]map[string]string // connector -> canonical -> provider
	billing map[string]map[string]string
}

func newExpectedHarness(t *testing.T, rows []connector.Connector, script ...scripted) *expectedHarness {
	t.Helper()
	h := &expectedHarness{
		invoker: &scriptedInvoker{script: script},
		plans:   map[string]map[string]string{connZM: {"zm-unlimited": "ZM_PLAN_1"}, connDX: {"dx-unlimited": "DX_PLAN_1"}},
		billing: map[string]map[string]string{connZM: {"zm-retail": "ZMB01"}, connDX: {"dx-retail": "DXM0002"}},
	}
	registry := pc.NewRegistry()
	if err := registry.Register(nexusadapter.NewRegistered(func(connectorID string) nexusadapter.PlanMapper {
		// The maps are read at call time, so a test's change is seen by the
		// next resolution.
		return &mutableMappings{activationMappings{
			fakeMappings: fakeMappings{connectorID: connectorID},
			plans:        h.plans[connectorID], billing: h.billing[connectorID],
		}}
	})); err != nil {
		t.Fatal(err)
	}
	h.gw = NewUsecase(&fakeConnectors{rows: rows}, registry, h.invoker, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return h
}

func check(plan, billing, expPlan, expBilling string) *pc.SIMActivationMappingCheck {
	return &pc.SIMActivationMappingCheck{PlanReference: plan, BillingReference: billing,
		ExpectedProviderPlan: expPlan, ExpectedProviderBillingCode: expBilling}
}

func acceptedAnswer() scripted {
	return scripted{res: interpreted(
		`{"result":[{"result":"00"}],"status":"`+activeStatus+`","iccid":"`+actICCID+`","transactionId":"T-1"}`, "SUCCESS", "00", "")}
}

func TestValidateActivationMappingIsReadOnly(t *testing.T) {
	h := newExpectedHarness(t, brandConnectors())
	cases := []struct {
		name   string
		in     *pc.SIMActivationMappingCheck
		want   string
		fields []string
	}{
		{"match", check("zm-unlimited", "zm-retail", "ZM_PLAN_1", "ZMB01"), pc.MappingMatch, []string{}},
		{"plan differs", check("zm-unlimited", "zm-retail", "ZM_PLAN_9", "ZMB01"), pc.MappingMismatch, []string{"plan"}},
		{"billing differs", check("zm-unlimited", "zm-retail", "ZM_PLAN_1", "ZMB09"), pc.MappingMismatch, []string{"billing_code"}},
		{"plan unmapped", check("zm-nothing", "zm-retail", "ZM_PLAN_1", "ZMB01"), pc.MappingUnmapped, []string{}},
		{"billing unmapped", check("zm-unlimited", "zm-nothing", "ZM_PLAN_1", "ZMB01"), pc.MappingUnmapped, []string{}},
		// Another brand's references are not registered on this tenant's connector.
		{"other brand's references", check("dx-unlimited", "dx-retail", "DX_PLAN_1", "DXM0002"), pc.MappingUnmapped, []string{}},
	}
	for _, c := range cases {
		got, err := h.gw.ValidateSIMActivationMapping(ctxFor(tenantZM), c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got.Result != c.want || !reflect.DeepEqual(got.MismatchedFields, c.fields) || got.Provider != "nexus" {
			t.Fatalf("%s: got %+v", c.name, got)
		}
		raw, _ := json.Marshal(got)
		for _, v := range []string{"ZM_PLAN_1", "ZMB01", "DX_PLAN_1"} {
			if c.want != pc.MappingMatch && strings.Contains(string(raw), v) {
				t.Fatalf("%s: answer discloses a provider value: %s", c.name, raw)
			}
		}
	}
	// Nothing reached the invocation layer, so no Idempotency-Key was claimed
	// and no invocation was recorded.
	if len(h.invoker.gotRequests) != 0 {
		t.Fatalf("validation reached the invocation layer %d times", len(h.invoker.gotRequests))
	}
}

func TestValidateActivationMappingRefusesInvalidRequests(t *testing.T) {
	h := newExpectedHarness(t, brandConnectors())
	for name, in := range map[string]*pc.SIMActivationMappingCheck{
		"nil":                  nil,
		"no expected codes":    check("zm-unlimited", "zm-retail", "", ""),
		"DXT0001 as reference": check("DXT0001", "zm-retail", "ZM_PLAN_1", "ZMB01"),
	} {
		_, err := h.gw.ValidateSIMActivationMapping(ctxFor(tenantZM), in)
		assertCode(t, err, pc.ErrCodeInvalidRequest)
		_ = name
	}
	// A tenant with no connector cannot validate anything.
	_, err := h.gw.ValidateSIMActivationMapping(ctxFor("a1000000-0000-4000-8000-000000000077"), check("zm-unlimited", "zm-retail", "ZM_PLAN_1", "ZMB01"))
	if err == nil {
		t.Fatal("a tenant without a connector validated a mapping")
	}
	if len(h.invoker.gotRequests) != 0 {
		t.Fatal("a refused validation reached the invocation layer")
	}
}

// Dispatch rejects drift on its own: the mapping changes after a MATCH and the
// activation is refused before the invocation layer is reached.
func TestDispatchIndependentlyRejectsMappingDrift(t *testing.T) {
	h := newExpectedHarness(t, brandConnectors(), acceptedAnswer())
	got, err := h.gw.ValidateSIMActivationMapping(ctxFor(tenantZM), check("zm-unlimited", "zm-retail", "ZM_PLAN_1", "ZMB01"))
	if err != nil || got.Result != pc.MappingMatch {
		t.Fatalf("validation: %+v %v", got, err)
	}
	// The registered plan changes between validation and activation.
	h.plans[connZM]["zm-unlimited"] = "ZM_PLAN_2"

	req := activateReq("zm-unlimited", "zm-retail")
	req.ExpectedProviderPlan, req.ExpectedProviderBillingCode = "ZM_PLAN_1", "ZMB01"
	_, err = h.gw.ActivateSIM(ctxFor(tenantZM), req)
	e := assertCode(t, err, pc.ErrCodeInvalidRequest)
	if e.Reason != pc.ReasonProviderCodeMismatch {
		t.Fatalf("reason = %q", e.Reason)
	}
	if len(h.invoker.gotRequests) != 0 {
		t.Fatal("a drifted activation reached the invocation layer (key claimed / sent)")
	}
}

// Matching expected codes send exactly the request a grandfathered activation
// (no expected codes) sends, so the key's fingerprint is unchanged.
func TestExpectedCodesDoNotChangeTheInvokedRequest(t *testing.T) {
	plain := newExpectedHarness(t, brandConnectors(), acceptedAnswer())
	if _, err := plain.gw.ActivateSIM(ctxFor(tenantZM), activateReq("zm-unlimited", "zm-retail")); err != nil {
		t.Fatalf("grandfathered activation: %v", err)
	}
	checked := newExpectedHarness(t, brandConnectors(), acceptedAnswer())
	req := activateReq("zm-unlimited", "zm-retail")
	req.ExpectedProviderPlan, req.ExpectedProviderBillingCode = "ZM_PLAN_1", "ZMB01"
	if _, err := checked.gw.ActivateSIM(ctxFor(tenantZM), req); err != nil {
		t.Fatalf("verified activation: %v", err)
	}
	if len(plain.invoker.gotRequests) != 1 || len(checked.invoker.gotRequests) != 1 {
		t.Fatal("each activation should reach the invocation layer once")
	}
	if !reflect.DeepEqual(plain.invoker.gotRequests[0], checked.invoker.gotRequests[0]) {
		t.Fatalf("invoked requests differ:\n%+v\n%+v", plain.invoker.gotRequests[0], checked.invoker.gotRequests[0])
	}
}

// stubNoResolver is a provisioning adapter that cannot resolve without sending.
type stubNoResolver struct{}

func (stubNoResolver) Provider() string           { return "stubprov" }
func (stubNoResolver) Capability() pc.Capability  { return pc.CapabilityProvisioning }
func (stubNoResolver) APIVersion() string         { return "v0" }
func (stubNoResolver) Operations() []pc.Operation { return []pc.Operation{pc.OpSIMActivate} }
func (stubNoResolver) Parse(context.Context, pc.Operation, int, []byte) (any, error) {
	return &pc.ProvisioningResult{State: pc.ServicePending}, nil
}
func (stubNoResolver) Build(_ context.Context, _ pc.Operation, canonical any) (*pc.ProviderCall, error) {
	req := canonical.(*pc.SIMActivateRequest)
	return &pc.ProviderCall{OperationName: "stub_activate", Body: []byte(`{}`), ContentType: "application/json", IdempotencyKey: req.IdempotencyKey}, nil
}

func TestAdapterWithoutResolverRefusesExpectedCodes(t *testing.T) {
	registry := pc.NewRegistry()
	if err := registry.Register(stubNoResolver{}); err != nil {
		t.Fatal(err)
	}
	conn := nexusConnector(connZM, tenantZM, connector.StatusActive, "")
	conn.ProviderName = "stubprov"
	invoker := &scriptedInvoker{}
	gw := NewUsecase(&fakeConnectors{rows: []connector.Connector{conn}}, registry, invoker, slog.New(slog.NewTextHandler(io.Discard, nil)))

	req := activateReq("zm-unlimited", "zm-retail")
	req.ExpectedProviderPlan, req.ExpectedProviderBillingCode = "ZM_PLAN_1", "ZMB01"
	_, err := gw.ActivateSIM(ctxFor(tenantZM), req)
	assertCode(t, err, pc.ErrCodeUnsupported)
	_, err = gw.ValidateSIMActivationMapping(ctxFor(tenantZM), check("zm-unlimited", "zm-retail", "ZM_PLAN_1", "ZMB01"))
	assertCode(t, err, pc.ErrCodeUnsupported)
	if len(invoker.gotRequests) != 0 {
		t.Fatal("an unverifiable activation reached the invocation layer")
	}
}

// transatelMappings is the registry view the Transatel adapter reads.
type transatelMappings map[dommap.Kind]map[string]string // kind -> canonical -> provider

func (m transatelMappings) ResolveForward(_ context.Context, _ string, kind dommap.Kind, canonical string) (string, error) {
	return m[kind][canonical], nil
}

func (m transatelMappings) ResolveReverse(_ context.Context, _ string, kind dommap.Kind, provider string) (string, error) {
	for c, p := range m[kind] {
		if p == provider {
			return c, nil
		}
	}
	return "", nil
}

// Transatel billing fails closed through the gateway: validation answers
// BILLING_UNVERIFIABLE and the activation is refused before anything is sent.
func TestTransatelBillingFailsClosedThroughTheGateway(t *testing.T) {
	registry := pc.NewRegistry()
	if err := registry.Register(transateladapter.New(transatelMappings{
		dommap.KindPlan:        {"uk-10gb": "Zoiko 10GB"},
		dommap.KindBillingCode: {"transatel.activation_profile": "Commercial Zoiko"},
	})); err != nil {
		t.Fatal(err)
	}
	conn := nexusConnector(connZM, tenantZM, connector.StatusActive, "")
	conn.ProviderName = transateladapter.ProviderName
	invoker := &scriptedInvoker{}
	gw := NewUsecase(&fakeConnectors{rows: []connector.Connector{conn}}, registry, invoker, slog.New(slog.NewTextHandler(io.Discard, nil)))

	got, err := gw.ValidateSIMActivationMapping(ctxFor(tenantZM), check("uk-10gb", "any-billing", "Zoiko 10GB", "SYN-BILL-1"))
	if err != nil || got.Result != pc.MappingBillingUnverifiable {
		t.Fatalf("validation: %+v %v", got, err)
	}
	req := activateReq("uk-10gb", "any-billing")
	req.ExpectedProviderPlan, req.ExpectedProviderBillingCode = "Zoiko 10GB", "SYN-BILL-1"
	_, err = gw.ActivateSIM(ctxFor(tenantZM), req)
	if e := assertCode(t, err, pc.ErrCodeInvalidRequest); e.Reason != pc.ReasonBillingCodeUnverifiable {
		t.Fatalf("reason = %q", e.Reason)
	}
	if len(invoker.gotRequests) != 0 {
		t.Fatal("a Transatel activation with expected codes reached the invocation layer")
	}
}
