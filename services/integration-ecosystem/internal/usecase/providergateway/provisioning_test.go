package providergateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	nexusadapter "zoikonex/integration-ecosystem/internal/adapter/nexus"
	stripeadapter "zoikonex/integration-ecosystem/internal/adapter/stripe"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
)

// Canonical provisioning reads through the gateway (Nexus).
//
// Properties under test:
//   - The adapter is bound to the resolved connector for every call, and its
//     mappings are that connector's, for the caller's tenant only.
//   - The answer is read from the invocation layer's registry classification —
//     never re-classified, never read when no classification exists.
//   - Subscriber state is UNKNOWN unless a registered STATUS mapping says
//     otherwise. Never ACTIVE by default.
//   - A SANDBOX connector serves a read only in UAT-on-production, and a device
//     lookup — whose IMEI/TAC the test-subscriber allowlist cannot check — is
//     refused in UAT before dispatch.
//   - No provisioning write is reachable.

const (
	tenantA = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	tenantB = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
)

// fakeMappings stands in for the registered-mapping repository. Entries are
// keyed by tenant and connector, as the real one is filtered.
type fakeMappings struct {
	connectorID string
	// statuses: tenant -> connector -> provider status -> canonical value.
	statuses map[string]map[string]map[string]string
}

func (m *fakeMappings) ToProviderPlan(context.Context, string) (string, error) { return "", nil }
func (m *fakeMappings) ToProviderBillingCode(context.Context, string) (string, error) {
	return "", nil
}
func (m *fakeMappings) ToCanonicalPlan(context.Context, string) (string, error) {
	return "", nil
}
func (m *fakeMappings) ToCanonicalFeatures(context.Context, []string) ([]string, error) {
	return nil, nil
}
func (m *fakeMappings) ToCanonicalStatus(ctx context.Context, status string) pc.ServiceState {
	v, ok := m.statuses[postgres.GetTenantID(ctx)][m.connectorID][status]
	if !ok {
		return pc.ServiceUnknown
	}
	return nexusadapter.CanonicalServiceState(v)
}

func nexusConnector(id, tenant, status, uatMode string) connector.Connector {
	return connector.Connector{
		ConnectorID:   id,
		TenantID:      tenant,
		ConnectorName: "nexus-" + id,
		ConnectorType: string(pc.CapabilityProvisioning),
		ProviderName:  "nexus",
		Status:        status,
		UATMode:       uatMode,
	}
}

type provHarness struct {
	gw      Usecase
	invoker *fakeInvoker
	bound   []string
}

func newProvHarness(t *testing.T, rows []connector.Connector, statuses map[string]map[string]map[string]string,
	res *invocationUC.Result, invokeErr error) *provHarness {
	t.Helper()
	h := &provHarness{invoker: &fakeInvoker{result: res, err: invokeErr}}
	registry := pc.NewRegistry()
	if err := registry.Register(stripeadapter.New()); err != nil {
		t.Fatalf("register stripe: %v", err)
	}
	// Registered exactly as cmd/server/main.go does: a factory, not a mapper.
	if err := registry.Register(nexusadapter.NewRegistered(func(connectorID string) nexusadapter.PlanMapper {
		h.bound = append(h.bound, connectorID)
		return &fakeMappings{connectorID: connectorID, statuses: statuses}
	})); err != nil {
		t.Fatalf("register nexus: %v", err)
	}
	h.gw = NewUsecase(&fakeConnectors{rows: rows}, registry, h.invoker, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return h
}

func ctxFor(tenant string) context.Context {
	return context.WithValue(context.Background(), postgres.TenantIDKey, tenant)
}

func interpreted(body, class, code, msg string) *invocationUC.Result {
	return &invocationUC.Result{
		InvocationID: "inv_nx_1", Status: 200, Body: []byte(body), Attempts: 1, DurationMs: 90,
		Outcome: "SUCCESS", Provider: "nexus", OutcomeClass: class, ProviderCode: code, ProviderMessage: msg,
	}
}

func subscriberReq() *pc.SubscriberGetRequest {
	return &pc.SubscriberGetRequest{Subscriber: pc.SubscriberRef{MSISDN: "12065550100"}}
}

const subscriberBody = `{"result":[{"result":"100","status":"SUCCESS"}],"msisdn":"12065550100","status":"A"}`

func statusMap(tenant, conn, provider, canonical string) map[string]map[string]map[string]string {
	return map[string]map[string]map[string]string{tenant: {conn: {provider: canonical}}}
}

// ─── happy path, binding, no idempotency on a read ───────────────────────────

func TestSubscriberLookupBindsTheResolvedConnectorAndUsesItsStatusMapping(t *testing.T) {
	h := newProvHarness(t,
		[]connector.Connector{nexusConnector("conn-a", tenantA, connector.StatusActive, "")},
		statusMap(tenantA, "conn-a", "A", "ACTIVE"),
		interpreted(subscriberBody, "SUCCESS", "100", ""), nil)

	result, err := h.gw.GetSubscriber(ctxFor(tenantA), subscriberReq())
	if err != nil {
		t.Fatalf("GetSubscriber: %v", err)
	}
	resp, ok := result.Response.(*pc.SubscriberGetResponse)
	if !ok {
		t.Fatalf("Response is %T", result.Response)
	}
	if resp.State != pc.ServiceActive {
		t.Errorf("state = %s, want ACTIVE from the registered mapping", resp.State)
	}
	if len(h.bound) != 1 || h.bound[0] != "conn-a" {
		t.Errorf("adapter bound to %v, want exactly [conn-a]", h.bound)
	}
	got := h.invoker.gotRequests[0]
	if got.ConnectorID != "conn-a" || got.Operation != "nexus_subscriber_information" {
		t.Errorf("invoked %s/%s", got.ConnectorID, got.Operation)
	}
	if got.IdempotencyKey != "" {
		t.Errorf("a read carried idempotency key %q", got.IdempotencyKey)
	}
	if result.InvocationID != "inv_nx_1" || result.ContractVersion != pc.ContractVersion {
		t.Errorf("provenance missing: %+v", result)
	}
}

// ─── UNKNOWN, never ACTIVE ───────────────────────────────────────────────────

// A status the Nexus adapter does not know, with no registered mapping for it,
// is UNKNOWN. (ACTIVE, SUSPEND and DEACTIVATED are translated by the adapter
// itself, #173.)
func TestUnmappedSubscriberStatusIsUnknownNeverActive(t *testing.T) {
	for _, status := range []string{"A", "active", "Active", "SUCCESS", "", "ZZ"} {
		body := `{"result":[{"result":"100"}],"msisdn":"12065550100","status":"` + status + `"}`
		// A mapping exists — but for a different status string. Nothing applies.
		h := newProvHarness(t,
			[]connector.Connector{nexusConnector("conn-a", tenantA, connector.StatusActive, "")},
			statusMap(tenantA, "conn-a", "SOMETHING_ELSE", "ACTIVE"),
			interpreted(body, "SUCCESS", "100", ""), nil)

		result, err := h.gw.GetSubscriber(ctxFor(tenantA), subscriberReq())
		if err != nil {
			t.Fatalf("status %q: %v", status, err)
		}
		if got := result.Response.(*pc.SubscriberGetResponse).State; got != pc.ServiceUnknown {
			t.Errorf("status %q mapped to %s with no registered mapping, want UNKNOWN", status, got)
		}
	}
}

func TestAMalformedCanonicalMappingIsUnknown(t *testing.T) {
	h := newProvHarness(t,
		[]connector.Connector{nexusConnector("conn-a", tenantA, connector.StatusActive, "")},
		statusMap(tenantA, "conn-a", "A", "LIVE"),
		interpreted(subscriberBody, "SUCCESS", "100", ""), nil)

	result, err := h.gw.GetSubscriber(ctxFor(tenantA), subscriberReq())
	if err != nil {
		t.Fatalf("GetSubscriber: %v", err)
	}
	if got := result.Response.(*pc.SubscriberGetResponse).State; got != pc.ServiceUnknown {
		t.Errorf("a mapping to %q produced %s, want UNKNOWN", "LIVE", got)
	}
}

// ─── tenant isolation ────────────────────────────────────────────────────────

func TestTenantsResolveOnlyTheirOwnConnectorAndMappings(t *testing.T) {
	rows := []connector.Connector{
		nexusConnector("conn-a", tenantA, connector.StatusActive, ""),
		nexusConnector("conn-b", tenantB, connector.StatusActive, ""),
	}
	// Only tenant A has registered "A" → ACTIVE, on its own connector.
	statuses := statusMap(tenantA, "conn-a", "A", "ACTIVE")

	hb := newProvHarness(t, rows, statuses, interpreted(subscriberBody, "SUCCESS", "100", ""), nil)
	result, err := hb.gw.GetSubscriber(ctxFor(tenantB), subscriberReq())
	if err != nil {
		t.Fatalf("tenant B: %v", err)
	}
	if got := hb.invoker.gotRequests[0].ConnectorID; got != "conn-b" {
		t.Fatalf("tenant B invoked %s — a cross-tenant connector", got)
	}
	if hb.bound[0] != "conn-b" {
		t.Errorf("tenant B's adapter was bound to %s", hb.bound[0])
	}
	if got := result.Response.(*pc.SubscriberGetResponse).State; got != pc.ServiceUnknown {
		t.Errorf("tenant B read state %s through tenant A's mapping", got)
	}

	ha := newProvHarness(t, rows, statuses, interpreted(subscriberBody, "SUCCESS", "100", ""), nil)
	result, err = ha.gw.GetSubscriber(ctxFor(tenantA), subscriberReq())
	if err != nil {
		t.Fatalf("tenant A: %v", err)
	}
	if ha.invoker.gotRequests[0].ConnectorID != "conn-a" || result.Response.(*pc.SubscriberGetResponse).State != pc.ServiceActive {
		t.Errorf("tenant A did not resolve its own connector and mapping")
	}
}

func TestNoTenantResolvesNoConnector(t *testing.T) {
	h := newProvHarness(t,
		[]connector.Connector{nexusConnector("conn-a", tenantA, connector.StatusActive, "")},
		nil, interpreted(subscriberBody, "SUCCESS", "100", ""), nil)
	_, err := h.gw.GetSubscriber(context.Background(), subscriberReq())
	assertCode(t, err, pc.ErrCodeUnsupported)
	if len(h.invoker.gotRequests) != 0 {
		t.Error("a call with no tenant reached the invocation layer")
	}
}

// ─── SANDBOX / UAT resolution ────────────────────────────────────────────────

func TestUATOnProductionConnectorServesSubscriberReads(t *testing.T) {
	h := newProvHarness(t,
		[]connector.Connector{nexusConnector("conn-uat", tenantA, connector.StatusSandbox, guardrail.UATProductionTestSubscribers)},
		nil, interpreted(subscriberBody, "SUCCESS", "100", ""), nil)
	if _, err := h.gw.GetSubscriber(ctxFor(tenantA), subscriberReq()); err != nil {
		t.Fatalf("UAT read: %v", err)
	}
	if h.invoker.gotRequests[0].ConnectorID != "conn-uat" {
		t.Error("the UAT connector was not used")
	}
}

func TestProviderSandboxConnectorIsNotResolved(t *testing.T) {
	h := newProvHarness(t,
		[]connector.Connector{nexusConnector("conn-sbx", tenantA, connector.StatusSandbox, guardrail.UATProviderSandbox)},
		nil, interpreted(subscriberBody, "SUCCESS", "100", ""), nil)
	_, err := h.gw.GetSubscriber(ctxFor(tenantA), subscriberReq())
	assertCode(t, err, pc.ErrCodeUnsupported)
	if len(h.invoker.gotRequests) != 0 {
		t.Error("a PROVIDER_SANDBOX connector was invoked")
	}
}

// Q7: a device lookup cannot be validated against the test-subscriber allowlist,
// so in UAT it is refused before anything is dispatched.
func TestDeviceLookupIsRefusedInUATBeforeDispatch(t *testing.T) {
	h := newProvHarness(t,
		[]connector.Connector{nexusConnector("conn-uat", tenantA, connector.StatusSandbox, guardrail.UATProductionTestSubscribers)},
		nil, interpreted(`{"imei":"356938035643809"}`, "SUCCESS", "100", ""), nil)
	_, err := h.gw.GetDevice(ctxFor(tenantA), &pc.DeviceGetRequest{IMEI: "356938035643809"})
	canonical := assertCode(t, err, pc.ErrCodeUnsupported)
	if !strings.Contains(canonical.Message, "UAT") {
		t.Errorf("message %q should say the refusal is because of UAT", canonical.Message)
	}
	if len(h.invoker.gotRequests) != 0 {
		t.Error("a UAT device lookup was dispatched")
	}
}

func TestDeviceLookupOnAnActiveConnector(t *testing.T) {
	h := newProvHarness(t,
		[]connector.Connector{nexusConnector("conn-a", tenantA, connector.StatusActive, "")},
		nil, interpreted(`{"resultCode":{"code":"100"},"result":{"deviceInfo":[{"imei":"356938035643809","model":"SM-S921U"}]}}`, "SUCCESS", "", ""), nil)
	result, err := h.gw.GetDevice(ctxFor(tenantA), &pc.DeviceGetRequest{IMEI: "356938035643809"})
	if err != nil {
		t.Fatalf("GetDevice: %v", err)
	}
	info := result.Response.(*pc.DeviceInfo)
	if info.IMEI != "356938035643809" || info.Model != "SM-S921U" || info.VoLTECapable != pc.CapableUnknown {
		t.Errorf("device not read from the swagger shape, or a capability was guessed: %+v", info)
	}
	if h.invoker.gotRequests[0].Operation != "nexus_device_info" {
		t.Errorf("operation = %s", h.invoker.gotRequests[0].Operation)
	}
}

func TestActiveAndUATConnectorsTogetherAreAmbiguous(t *testing.T) {
	h := newProvHarness(t, []connector.Connector{
		nexusConnector("conn-a", tenantA, connector.StatusActive, ""),
		nexusConnector("conn-uat", tenantA, connector.StatusSandbox, guardrail.UATProductionTestSubscribers),
	}, nil, interpreted(subscriberBody, "SUCCESS", "100", ""), nil)
	_, err := h.gw.GetSubscriber(ctxFor(tenantA), subscriberReq())
	assertCode(t, err, pc.ErrCodeUnsupported)
	if len(h.invoker.gotRequests) != 0 {
		t.Error("an ambiguous resolution was dispatched")
	}
}

// Widening to SANDBOX is for provisioning reads only.
func TestSandboxIsNeverResolvedForPayments(t *testing.T) {
	sbx := stripeConnector("conn-sbx")
	sbx.Status = connector.StatusSandbox
	sbx.UATMode = guardrail.UATProductionTestSubscribers
	gw, _, invoker := newHarness(t, []connector.Connector{sbx}, providerOK(requiresCaptureBody), nil)
	_, err := gw.Authorize(tenantCtx(), authorizeRequest())
	assertCode(t, err, pc.ErrCodeUnsupported)
	if len(invoker.gotRequests) != 0 {
		t.Error("a SANDBOX payment connector was invoked")
	}
}

// ─── registry classification is the only classifier ──────────────────────────

func TestBusinessRejectionIsDeclinedWithMaskedProviderMessage(t *testing.T) {
	h := newProvHarness(t,
		[]connector.Connector{nexusConnector("conn-a", tenantA, connector.StatusActive, "")},
		nil,
		interpreted(`{"resultCode":"105","message":"subscriber 12065550100 is not valid"}`,
			"BUSINESS_REJECTION", "105", "subscriber 12065550100 is not valid"), nil)

	_, err := h.gw.GetSubscriber(ctxFor(tenantA), subscriberReq())
	canonical := assertCode(t, err, pc.ErrCodeDeclined)
	if canonical.ProviderCode != "105" || canonical.Retryable {
		t.Errorf("provider_code=%q retryable=%v", canonical.ProviderCode, canonical.Retryable)
	}
	if strings.Contains(canonical.ProviderMessage, "12065550100") || !strings.Contains(canonical.ProviderMessage, "0100") {
		t.Errorf("provider message not masked to the last four digits: %q", canonical.ProviderMessage)
	}
}

func TestAnUninterpretedAnswerIsNeverRead(t *testing.T) {
	h := newProvHarness(t,
		[]connector.Connector{nexusConnector("conn-a", tenantA, connector.StatusActive, "")},
		statusMap(tenantA, "conn-a", "A", "ACTIVE"),
		interpreted(subscriberBody, "", "", ""), nil)
	_, err := h.gw.GetSubscriber(ctxFor(tenantA), subscriberReq())
	assertCode(t, err, pc.ErrCodeUnmapped)
}

func TestReadClassificationsMapToTheCanonicalTaxonomy(t *testing.T) {
	cases := map[string]pc.ErrorCode{
		"NOT_FOUND":    pc.ErrCodeNotFound,
		"RATE_LIMITED": pc.ErrCodeRateLimited,
		"AUTH_FAILURE": pc.ErrCodeAuthentication,
		"TRANSIENT":    pc.ErrCodeProviderUnavailable,
		"UNMAPPED":     pc.ErrCodeUnmapped,
		"PENDING":      pc.ErrCodeUnmapped,
	}
	for class, want := range cases {
		h := newProvHarness(t,
			[]connector.Connector{nexusConnector("conn-a", tenantA, connector.StatusActive, "")},
			nil, interpreted(`{"result":[{"result":"X1"}]}`, class, "X1", ""), nil)
		_, err := h.gw.GetSubscriber(ctxFor(tenantA), subscriberReq())
		var canonical *pc.Error
		if !errors.As(err, &canonical) || canonical.Code != want {
			t.Errorf("%s: want %s, got %v", class, want, err)
		}
	}
}

// ─── refusals before dispatch ────────────────────────────────────────────────

func TestUATGuardrailRefusalIsAnInvalidRequestNotAnOutage(t *testing.T) {
	for _, cause := range []error{guardrail.ErrNotATestSubscriber, guardrail.ErrNoSubscriberInCall, invocationUC.ErrUATUnreadableRequest} {
		res := &invocationUC.Result{InvocationID: "inv_r", Attempts: 0, Outcome: "REJECTED"}
		h := newProvHarness(t,
			[]connector.Connector{nexusConnector("conn-uat", tenantA, connector.StatusSandbox, guardrail.UATProductionTestSubscribers)},
			nil, res, cause)
		_, err := h.gw.GetSubscriber(ctxFor(tenantA), subscriberReq())
		canonical := assertCode(t, err, pc.ErrCodeInvalidRequest)
		if canonical.Retryable {
			t.Errorf("%v: a guardrail refusal was marked retryable", cause)
		}
	}
}

func TestInvalidLookupNeverResolvesAConnector(t *testing.T) {
	h := newProvHarness(t,
		[]connector.Connector{nexusConnector("conn-a", tenantA, connector.StatusActive, "")},
		nil, interpreted(subscriberBody, "SUCCESS", "", ""), nil)
	_, err := h.gw.GetSubscriber(ctxFor(tenantA), &pc.SubscriberGetRequest{Subscriber: pc.SubscriberRef{SubscriberID: "sub_1"}})
	assertCode(t, err, pc.ErrCodeInvalidRequest)
	_, err = h.gw.GetDevice(ctxFor(tenantA), &pc.DeviceGetRequest{})
	assertCode(t, err, pc.ErrCodeInvalidRequest)
	if len(h.invoker.gotRequests) != 0 || len(h.bound) != 0 {
		t.Error("an invalid lookup reached resolution")
	}
}

// ─── no provisioning write is reachable ──────────────────────────────────────

func TestProvisioningWritesAreNotExposed(t *testing.T) {
	h := newProvHarness(t,
		[]connector.Connector{nexusConnector("conn-a", tenantA, connector.StatusActive, "")},
		nil, interpreted(`{}`, "SUCCESS", "", ""), nil)
	u := h.gw.(*usecase)
	for _, op := range []pc.Operation{pc.OpSIMActivate, pc.OpSubscriberSuspend, pc.OpSubscriberRestore} {
		_, err := u.dispatch(ctxFor(tenantA), op, &pc.ServiceChangeRequest{}, nil)
		assertCode(t, err, pc.ErrCodeUnsupported)
	}
	if len(h.invoker.gotRequests) != 0 {
		t.Error("a provisioning write reached the invocation layer")
	}
}

// The canonical result carries no Nexus vocabulary.
func TestSubscriberResultCarriesNoProviderVocabulary(t *testing.T) {
	body := `{"result":[{"result":"100"}],"msisdn":"12065550100","status":"A",` +
		`"data":{"planCode":"TMO_UNL_50","socs":"WFCM,TETH","subscriberId":"NX-1"}}`
	h := newProvHarness(t,
		[]connector.Connector{nexusConnector("conn-a", tenantA, connector.StatusActive, "")},
		nil, interpreted(body, "SUCCESS", "100", ""), nil)
	result, err := h.gw.GetSubscriber(ctxFor(tenantA), subscriberReq())
	if err != nil {
		t.Fatalf("GetSubscriber: %v", err)
	}
	encoded, _ := json.Marshal(result)
	for _, leak := range []string{"TMO_UNL_50", "WFCM", "socs", "planCode", "resultCode"} {
		if strings.Contains(string(encoded), leak) {
			t.Errorf("provider vocabulary %q reached the canonical result: %s", leak, encoded)
		}
	}
}
