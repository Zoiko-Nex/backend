package providergateway

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	nexusadapter "zoikonex/integration-ecosystem/internal/adapter/nexus"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
)

// The canonical SIM activation and its status read (approved 2026-12-18).
//
// Properties under test:
//   - SIM activation is the only provisioning write reachable; suspend,
//     restore and terminate stay refused before resolution.
//   - Plan and billing codes come only from the connector's registered
//     mappings; an unmapped one is refused before anything is sent.
//   - The write carries the caller's Idempotency-Key to the invocation layer,
//     which sends it at most once.
//   - The write's answer is never a confirmation, however it reads.
//   - A replay of the key sends nothing and is reported as such.
//   - CONFIRMED needs authoritative evidence naming the same ICCID: the
//     provider's completing notification (by keyed HMAC) or a subscriber read
//     reporting ACTIVE. A refusal is REJECTED; an interrupted or ambiguous write
//     is OUTCOME_UNKNOWN, never NOT_SENT.
//   - Resolution is the tenant's own: another tenant's key is not found.

const (
	actICCID     = "8901260123456789012"
	otherICCID   = "8901260999999999999"
	actMSISDN    = "2065550100"
	actKey       = "prov-0001"
	testHashKey  = "0123456789abcdef0123456789abcdef"
	connZM       = "c1000000-0000-4000-8000-000000000005"
	connDX       = "c1000000-0000-4000-8000-000000000006"
	tenantZM     = "a1000000-0000-4000-8000-000000000001"
	tenantDX     = "a1000000-0000-4000-8000-000000000002"
	activeStatus = "A"
)

type activationMappings struct {
	fakeMappings
	plans   map[string]string
	billing map[string]string
}

func (m *activationMappings) ToProviderPlan(_ context.Context, ref string) (string, error) {
	return m.plans[ref], nil
}

func (m *activationMappings) ToProviderBillingCode(_ context.Context, ref string) (string, error) {
	return m.billing[ref], nil
}

// fakeOperations stands in for the operation reader: keyed by tenant,
// connector and key, as the real one is filtered.
type fakeOperations struct {
	ops     map[string]*invocation.Operation
	err     error
	gotConn string
}

func (f *fakeOperations) OperationByKey(ctx context.Context, connectorID, key string) (*invocation.Operation, error) {
	f.gotConn = connectorID
	if f.err != nil {
		return nil, f.err
	}
	return f.ops[postgres.GetTenantID(ctx)+"|"+connectorID+"|"+key], nil
}

// scriptedInvoker answers each call with the next scripted result.
type scriptedInvoker struct {
	fakeInvoker
	script []scripted
}

type scripted struct {
	res *invocationUC.Result
	err error
}

func (s *scriptedInvoker) Invoke(_ context.Context, req invocationUC.Request) (*invocationUC.Result, error) {
	s.gotRequests = append(s.gotRequests, req)
	if len(s.script) == 0 {
		return nil, errors.New("no scripted answer")
	}
	next := s.script[0]
	s.script = s.script[1:]
	return next.res, next.err
}

type activationHarness struct {
	gw      Usecase
	invoker *scriptedInvoker
	ops     *fakeOperations
	hasher  *guardrail.Hasher
}

func newActivationHarness(t *testing.T, rows []connector.Connector, script ...scripted) *activationHarness {
	t.Helper()
	hasher, err := guardrail.NewHasher([]byte(testHashKey))
	if err != nil {
		t.Fatal(err)
	}
	h := &activationHarness{invoker: &scriptedInvoker{script: script}, ops: &fakeOperations{ops: map[string]*invocation.Operation{}}, hasher: hasher}
	registry := pc.NewRegistry()
	if err := registry.Register(nexusadapter.NewRegistered(func(connectorID string) nexusadapter.PlanMapper {
		// Each brand's connector has its own registered values.
		plans := map[string]map[string]string{
			connZM: {"zm-unlimited": "ZM_PLAN_1"},
			connDX: {"dx-unlimited": "DX_PLAN_1"},
		}[connectorID]
		billing := map[string]map[string]string{
			connZM: {"zm-retail": "ZMB01"},
			connDX: {"dx-retail": "DXM0002"},
		}[connectorID]
		return &activationMappings{
			fakeMappings: fakeMappings{connectorID: connectorID, statuses: map[string]map[string]map[string]string{
				tenantZM: {connZM: {activeStatus: "ACTIVE"}},
				tenantDX: {connDX: {activeStatus: "ACTIVE"}},
			}},
			plans: plans, billing: billing,
		}
	})); err != nil {
		t.Fatal(err)
	}
	h.gw = NewUsecase(&fakeConnectors{rows: rows}, registry, h.invoker, slog.New(slog.NewTextHandler(io.Discard, nil)),
		WithActivationTracking(h.ops, hasher))
	return h
}

func brandConnectors() []connector.Connector {
	return []connector.Connector{
		nexusConnector(connZM, tenantZM, connector.StatusActive, ""),
		nexusConnector(connDX, tenantDX, connector.StatusActive, ""),
	}
}

func activateReq(plan, billing string) *pc.SIMActivateRequest {
	return &pc.SIMActivateRequest{
		Subscriber: pc.SubscriberRef{ICCID: actICCID}, PlanReference: plan, BillingReference: billing,
		PostalCode: "98101", IdempotencyKey: actKey,
	}
}

func statusReq(iccid string) *pc.ActivationStatusRequest {
	return &pc.ActivationStatusRequest{IdempotencyKey: actKey, Subscriber: pc.SubscriberRef{ICCID: iccid}}
}

func lookupAnswer(iccid, status string) scripted {
	body := `{"result":[{"result":"100","status":"SUCCESS"}],"msisdn":"` + actMSISDN + `","iccid":"` + iccid + `","status":"` + status + `"}`
	return scripted{res: interpreted(body, "SUCCESS", "100", "")}
}

func (h *activationHarness) record(tenant, conn string, op *invocation.Operation) {
	h.ops.ops[tenant+"|"+conn+"|"+actKey] = op
}

func (h *activationHarness) hmacOf(t *testing.T, iccid string) string {
	t.Helper()
	k, err := h.hasher.Key(guardrail.SubscriberRef{Type: guardrail.IdentifierICCID, Value: iccid})
	if err != nil {
		t.Fatal(err)
	}
	return k.HMAC
}

// ─── the write ────────────────────────────────────────────────────────────────

func TestSIMActivationIsTheOnlyProvisioningWriteExposed(t *testing.T) {
	h := newActivationHarness(t, brandConnectors())
	u := h.gw.(*usecase)
	for _, op := range []pc.Operation{pc.OpSubscriberSuspend, pc.OpSubscriberRestore, pc.OpSubscriberTerminate} {
		_, err := u.dispatch(ctxFor(tenantZM), op, &pc.ServiceChangeRequest{}, nil)
		assertCode(t, err, pc.ErrCodeUnsupported)
	}
	if len(h.invoker.gotRequests) != 0 {
		t.Error("a provisioning write other than activation reached the invocation layer")
	}
}

func TestActivateSIMUsesEachBrandsRegisteredMappingsAndItsKey(t *testing.T) {
	for _, c := range []struct {
		tenant, conn, plan, billing, wantPlan, wantBilling string
	}{
		{tenantZM, connZM, "zm-unlimited", "zm-retail", "ZM_PLAN_1", "ZMB01"},
		{tenantDX, connDX, "dx-unlimited", "dx-retail", "DX_PLAN_1", "DXM0002"},
	} {
		// A synchronous "ACTIVE" with result 00: still not a confirmation.
		h := newActivationHarness(t, brandConnectors(), scripted{res: interpreted(
			`{"result":[{"result":"00"}],"status":"`+activeStatus+`","iccid":"`+actICCID+`","transactionId":"T-1"}`, "SUCCESS", "00", "")})
		result, err := h.gw.ActivateSIM(ctxFor(c.tenant), activateReq(c.plan, c.billing))
		if err != nil {
			t.Fatalf("%s: ActivateSIM: %v", c.tenant, err)
		}
		resp := result.Response.(*pc.ProvisioningResult)
		if resp.Confirmed || resp.State != pc.ServicePending {
			t.Fatalf("%s: write answer = %+v, want PENDING and unconfirmed", c.tenant, resp)
		}
		if len(h.invoker.gotRequests) != 1 {
			t.Fatalf("%s: %d calls, want 1", c.tenant, len(h.invoker.gotRequests))
		}
		got := h.invoker.gotRequests[0]
		if got.ConnectorID != c.conn || got.IdempotencyKey != actKey || got.Operation != "nexus_subscriber_sim" {
			t.Fatalf("%s: request = %+v", c.tenant, got)
		}
		body := string(got.Body)
		if !strings.Contains(body, `"planId":"`+c.wantPlan+`"`) || !strings.Contains(body, `"billingCode":"`+c.wantBilling+`"`) {
			t.Fatalf("%s: body does not carry the brand's registered codes: %s", c.tenant, body)
		}
	}
}

func TestActivateSIMRefusesAnUnmappedOrOtherBrandsPlanBeforeSending(t *testing.T) {
	h := newActivationHarness(t, brandConnectors())
	// DriverX's plan on Zoiko Mobile USA's tenant: not registered there.
	_, err := h.gw.ActivateSIM(ctxFor(tenantZM), activateReq("dx-unlimited", "dx-retail"))
	assertCode(t, err, pc.ErrCodeInvalidRequest)
	_, err = h.gw.ActivateSIM(ctxFor(tenantDX), activateReq("dx-unlimited", "zm-retail"))
	assertCode(t, err, pc.ErrCodeInvalidRequest)
	_, err = h.gw.ActivateSIM(ctxFor(tenantDX), &pc.SIMActivateRequest{Subscriber: pc.SubscriberRef{ICCID: actICCID}, PlanReference: "dx-unlimited"})
	assertCode(t, err, pc.ErrCodeInvalidRequest) // no idempotency key
	if len(h.invoker.gotRequests) != 0 {
		t.Fatal("a refused activation reached the invocation layer")
	}
}

func TestActivateSIMRunsOnAUATConnectionOnlyInProductionTestSubscriberMode(t *testing.T) {
	uat := []connector.Connector{nexusConnector(connZM, tenantZM, connector.StatusSandbox, guardrail.UATProductionTestSubscribers)}
	h := newActivationHarness(t, uat, scripted{res: interpreted(`{"result":[{"result":"100"}],"status":"INPROGRESS"}`, "PENDING", "100", "")})
	if _, err := h.gw.ActivateSIM(ctxFor(tenantZM), activateReq("zm-unlimited", "zm-retail")); err != nil {
		t.Fatalf("UAT activation: %v", err)
	}

	sandbox := []connector.Connector{nexusConnector(connZM, tenantZM, connector.StatusSandbox, guardrail.UATProviderSandbox)}
	h = newActivationHarness(t, sandbox)
	_, err := h.gw.ActivateSIM(ctxFor(tenantZM), activateReq("zm-unlimited", "zm-retail"))
	assertCode(t, err, pc.ErrCodeUnsupported)
	if len(h.invoker.gotRequests) != 0 {
		t.Fatal("a provider-sandbox connection was used for an activation")
	}
}

func TestReplayedActivationSendsNothingAndIsNotParsed(t *testing.T) {
	h := newActivationHarness(t, brandConnectors(), scripted{
		res: &invocationUC.Result{InvocationID: "inv_1", Outcome: "PROVIDER_REJECTED", Replayed: true, ProviderTransactionID: "ZN-T"},
		err: errors.New("recorded refusal"),
	})
	result, err := h.gw.ActivateSIM(ctxFor(tenantZM), activateReq("zm-unlimited", "zm-retail"))
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if !result.Replayed || result.Response.(*pc.ProvisioningResult).Confirmed {
		t.Fatalf("replay = %+v", result)
	}
}

// ─── the status read ──────────────────────────────────────────────────────────

func TestActivationStatusNotSentWhenNoClaimExists(t *testing.T) {
	h := newActivationHarness(t, brandConnectors())
	st, err := h.gw.ActivationStatus(ctxFor(tenantZM), statusReq(actICCID))
	if err != nil || st.Status != pc.ActivationNotSent {
		t.Fatalf("status = %+v, %v", st, err)
	}
	if len(h.invoker.gotRequests) != 0 {
		t.Fatal("NOT_SENT ran a provider read")
	}
}

func TestActivationStatusInProgressThenOutcomeUnknownOnceStale(t *testing.T) {
	h := newActivationHarness(t, brandConnectors(), lookupAnswer(actICCID, "D"))
	h.record(tenantZM, connZM, &invocation.Operation{ClaimState: invocation.KeyInFlight, ClaimedAt: time.Now()})
	st, _ := h.gw.ActivationStatus(ctxFor(tenantZM), statusReq(actICCID))
	if st.Status != pc.ActivationInProgress {
		t.Fatalf("fresh claim = %s", st.Status)
	}
	h.record(tenantZM, connZM, &invocation.Operation{ClaimState: invocation.KeyInFlight,
		ClaimedAt: time.Now().Add(-invocationUC.StaleClaimAfter - time.Minute)})
	st, _ = h.gw.ActivationStatus(ctxFor(tenantZM), statusReq(actICCID))
	if st.Status != pc.ActivationOutcomeUnknown || st.MSISDN != "" {
		t.Fatalf("stale claim, subscriber not active = %+v", st)
	}
}

func TestActivationStatusConfirmedOnlyByAnActiveReadOfTheSameICCID(t *testing.T) {
	completed := &invocation.Operation{ClaimState: invocation.KeyCompleted, InvocationID: "inv_1",
		Outcome: invocation.OutcomeSuccess, ProviderTransactionID: "ZNTXN"}

	h := newActivationHarness(t, brandConnectors(), lookupAnswer(actICCID, activeStatus))
	h.record(tenantDX, connDX, completed)
	st, _ := h.gw.ActivationStatus(ctxFor(tenantDX), statusReq(actICCID))
	if st.Status != pc.ActivationConfirmed || st.ConfirmedBy != pc.ConfirmedBySubscriberLookup || st.MSISDN != actMSISDN {
		t.Fatalf("active read = %+v", st)
	}

	// Active, but for a different SIM: not evidence for this one.
	h = newActivationHarness(t, brandConnectors(), lookupAnswer(otherICCID, activeStatus))
	h.record(tenantDX, connDX, completed)
	st, _ = h.gw.ActivationStatus(ctxFor(tenantDX), statusReq(actICCID))
	if st.Status != pc.ActivationPending || st.MSISDN != "" {
		t.Fatalf("other SIM's read = %+v", st)
	}

	// Not active yet (unmapped state is UNKNOWN, never ACTIVE).
	h = newActivationHarness(t, brandConnectors(), lookupAnswer(actICCID, "INPROGRESS"))
	h.record(tenantDX, connDX, completed)
	st, _ = h.gw.ActivationStatus(ctxFor(tenantDX), statusReq(actICCID))
	if st.Status != pc.ActivationPending {
		t.Fatalf("pending read = %+v", st)
	}

	// The read failing is not evidence.
	h = newActivationHarness(t, brandConnectors(), scripted{err: errors.New("down")})
	h.record(tenantDX, connDX, completed)
	st, _ = h.gw.ActivationStatus(ctxFor(tenantDX), statusReq(actICCID))
	if st.Status != pc.ActivationPending {
		t.Fatalf("failed read = %+v", st)
	}
}

func TestActivationStatusAmbiguousWriteIsOutcomeUnknownUntilEvidence(t *testing.T) {
	for _, outcome := range []string{invocation.OutcomeTimeout, invocation.OutcomeOutcomeUnknown,
		invocation.OutcomeProviderError, invocation.OutcomeTransportError} {
		h := newActivationHarness(t, brandConnectors(), lookupAnswer(actICCID, "D"))
		h.record(tenantZM, connZM, &invocation.Operation{ClaimState: invocation.KeyCompleted, Outcome: outcome})
		st, _ := h.gw.ActivationStatus(ctxFor(tenantZM), statusReq(actICCID))
		if st.Status != pc.ActivationOutcomeUnknown {
			t.Errorf("%s = %s, want OUTCOME_UNKNOWN", outcome, st.Status)
		}
	}
	// ... and confirmed when the provider shows the line active.
	h := newActivationHarness(t, brandConnectors(), lookupAnswer(actICCID, activeStatus))
	h.record(tenantZM, connZM, &invocation.Operation{ClaimState: invocation.KeyCompleted, Outcome: invocation.OutcomeTimeout})
	st, _ := h.gw.ActivationStatus(ctxFor(tenantZM), statusReq(actICCID))
	if st.Status != pc.ActivationConfirmed {
		t.Fatalf("timed-out write, line active = %+v", st)
	}
}

func TestActivationStatusRejected(t *testing.T) {
	h := newActivationHarness(t, brandConnectors())
	h.record(tenantZM, connZM, &invocation.Operation{ClaimState: invocation.KeyCompleted,
		Outcome: invocation.OutcomeProviderRejected, ProviderResultCode: "107"})
	st, _ := h.gw.ActivationStatus(ctxFor(tenantZM), statusReq(actICCID))
	if st.Status != pc.ActivationRejected || st.ProviderResultCode != "107" {
		t.Fatalf("refused write = %+v", st)
	}
	// A final refusal in the notification, after the write was accepted.
	h.record(tenantZM, connZM, &invocation.Operation{ClaimState: invocation.KeyCompleted, Outcome: invocation.OutcomePending,
		CompletionFinal: true, CompletedOutcome: invocation.OutcomeProviderRejected, CompletedResultCode: "212"})
	st, _ = h.gw.ActivationStatus(ctxFor(tenantZM), statusReq(actICCID))
	if st.Status != pc.ActivationRejected || st.ProviderResultCode != "212" {
		t.Fatalf("refused by notification = %+v", st)
	}
	if len(h.invoker.gotRequests) != 0 {
		t.Fatal("a definite refusal ran a provider read")
	}
}

func TestActivationStatusConfirmedByTheNotificationOnlyWhenItNamesTheSIM(t *testing.T) {
	h := newActivationHarness(t, brandConnectors(), lookupAnswer(actICCID, activeStatus))
	h.record(tenantZM, connZM, &invocation.Operation{ClaimState: invocation.KeyCompleted, Outcome: invocation.OutcomePending,
		CompletionFinal: true, CompletedOutcome: invocation.OutcomeSuccess, CallbackICCIDHMAC: h.hmacOf(t, actICCID),
		CallbackRequestType: "ActivateSubscriber"})
	st, _ := h.gw.ActivationStatus(ctxFor(tenantZM), statusReq(actICCID))
	if st.Status != pc.ActivationConfirmed || st.ConfirmedBy != pc.ConfirmedByCallback || st.MSISDN != actMSISDN {
		t.Fatalf("matching notification = %+v", st)
	}

	// A success notification naming another SIM, and no active read: pending.
	h = newActivationHarness(t, brandConnectors(), lookupAnswer(actICCID, "INPROGRESS"))
	h.record(tenantZM, connZM, &invocation.Operation{ClaimState: invocation.KeyCompleted, Outcome: invocation.OutcomePending,
		CompletionFinal: true, CompletedOutcome: invocation.OutcomeSuccess, CallbackICCIDHMAC: h.hmacOf(t, otherICCID),
		CallbackRequestType: "ActivateSubscriber"})
	st, _ = h.gw.ActivationStatus(ctxFor(tenantZM), statusReq(actICCID))
	if st.Status != pc.ActivationPending {
		t.Fatalf("notification for another SIM = %+v", st)
	}
}

func TestActivationStatusIsTenantScoped(t *testing.T) {
	h := newActivationHarness(t, brandConnectors())
	// Zoiko Mobile USA's completed activation...
	h.record(tenantZM, connZM, &invocation.Operation{ClaimState: invocation.KeyCompleted, Outcome: invocation.OutcomeProviderRejected})
	// ...is not visible to DriverX under the same key.
	st, err := h.gw.ActivationStatus(ctxFor(tenantDX), statusReq(actICCID))
	if err != nil || st.Status != pc.ActivationNotSent || h.ops.gotConn != connDX {
		t.Fatalf("cross-tenant = %+v, %v (conn %s)", st, err, h.ops.gotConn)
	}
	// A tenant with no connector gets no answer at all.
	_, err = h.gw.ActivationStatus(ctxFor(tenantA), statusReq(actICCID))
	assertCode(t, err, pc.ErrCodeUnsupported)
}

func TestActivationStatusRequiresKeyICCIDAndTracking(t *testing.T) {
	h := newActivationHarness(t, brandConnectors())
	_, err := h.gw.ActivationStatus(ctxFor(tenantZM), &pc.ActivationStatusRequest{Subscriber: pc.SubscriberRef{ICCID: actICCID}})
	assertCode(t, err, pc.ErrCodeInvalidRequest)
	_, err = h.gw.ActivationStatus(ctxFor(tenantZM), &pc.ActivationStatusRequest{IdempotencyKey: actKey})
	assertCode(t, err, pc.ErrCodeInvalidRequest)

	untracked := NewUsecase(&fakeConnectors{rows: brandConnectors()}, pc.NewRegistry(), &fakeInvoker{},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	_, err = untracked.ActivationStatus(ctxFor(tenantZM), statusReq(actICCID))
	assertCode(t, err, pc.ErrCodeUnsupported)
}

// A success notification of another request type that carries this write's
// transaction id, even naming the same SIM, is not activation evidence.
func TestActivationStatusIgnoresANotificationOfAnotherType(t *testing.T) {
	for _, typ := range []string{"DeviceSwapNotification", "PortinMsisdn", ""} {
		h := newActivationHarness(t, brandConnectors(), lookupAnswer(actICCID, "INPROGRESS"))
		h.record(tenantZM, connZM, &invocation.Operation{ClaimState: invocation.KeyCompleted, Outcome: invocation.OutcomePending,
			CompletionFinal: true, CompletedOutcome: invocation.OutcomeSuccess, CallbackICCIDHMAC: h.hmacOf(t, actICCID),
			CallbackRequestType: typ})
		st, _ := h.gw.ActivationStatus(ctxFor(tenantZM), statusReq(actICCID))
		if st.Status != pc.ActivationPending || st.ConfirmedBy != "" {
			t.Fatalf("%q notification = %+v", typ, st)
		}
	}
	// The slug form is the same activation type.
	h := newActivationHarness(t, brandConnectors(), lookupAnswer(actICCID, activeStatus))
	h.record(tenantZM, connZM, &invocation.Operation{ClaimState: invocation.KeyCompleted, Outcome: invocation.OutcomePending,
		CompletionFinal: true, CompletedOutcome: invocation.OutcomeSuccess, CallbackICCIDHMAC: h.hmacOf(t, actICCID),
		CallbackRequestType: "activate_subscriber"})
	if st, _ := h.gw.ActivationStatus(ctxFor(tenantZM), statusReq(actICCID)); st.ConfirmedBy != pc.ConfirmedByCallback {
		t.Fatalf("slug notification = %+v", st)
	}
}

// A write sent through a connection that no longer resolves for the brand (it
// was replaced) is never reported as unsent: that would invite a second
// activation. Only the subscriber's state can settle it.
func TestActivationSentThroughAReplacedConnectionIsNeverNotSent(t *testing.T) {
	replaced := "c1000000-0000-4000-8000-0000000000aa"
	h := newActivationHarness(t, brandConnectors(), lookupAnswer(actICCID, "INPROGRESS"))
	h.record(tenantZM, connZM, &invocation.Operation{ConnectorID: replaced, ClaimState: invocation.KeyCompleted,
		Outcome: invocation.OutcomePending, ProviderTransactionID: "ZN0001"})
	st, err := h.gw.ActivationStatus(ctxFor(tenantZM), statusReq(actICCID))
	if err != nil || st.Status != pc.ActivationOutcomeUnknown {
		t.Fatalf("replaced connection = %+v, %v", st, err)
	}
	h = newActivationHarness(t, brandConnectors(), lookupAnswer(actICCID, activeStatus))
	h.record(tenantZM, connZM, &invocation.Operation{ConnectorID: replaced, ClaimState: invocation.KeyCompleted,
		Outcome: invocation.OutcomePending})
	if st, _ := h.gw.ActivationStatus(ctxFor(tenantZM), statusReq(actICCID)); st.Status != pc.ActivationConfirmed ||
		st.ConfirmedBy != pc.ConfirmedBySubscriberLookup {
		t.Fatalf("replaced connection, line active = %+v", st)
	}
}
