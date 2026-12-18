package onboarding_test

// End-to-end Nexus path: credential submission → login → invocation →
// classification, against a loopback Nexus.
//
// Each of these was broken independently before 2026-10-21, and each unit test
// passed regardless:
//   - the onboarding usecase dropped username/password/login_url before writing
//     the credential, so a stored Nexus credential could never log in;
//   - the gateway had no JWT_PASSWORD_GRANT support, so no Nexus call left the
//     process;
//   - the gateway recorded any HTTP 2xx as SUCCESS, so a refused activation
//     (HTTP 200 + GENS-0013) was logged as a successful one.
//
// This test fails if any one of them regresses.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	nexusadapter "zoikonex/integration-ecosystem/internal/adapter/nexus"
	"zoikonex/integration-ecosystem/internal/domain/capability"
	domconn "zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	dominv "zoikonex/integration-ecosystem/internal/domain/invocation"
	domonb "zoikonex/integration-ecosystem/internal/domain/onboarding"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
	domwh "zoikonex/integration-ecosystem/internal/domain/webhook"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	capabilityUC "zoikonex/integration-ecosystem/internal/usecase/capability"
	connectorUC "zoikonex/integration-ecosystem/internal/usecase/connector"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
	onboardingUC "zoikonex/integration-ecosystem/internal/usecase/onboarding"
)

// pendingNexusPath is the placeholder a connector carries until its credential is
// submitted. It names no secret.
const pendingNexusPath = "zoikonex/pending/nexus"

const (
	nexusUser     = "zoiko-api"
	nexusPassword = "TESTONLY-nexus-password-9f3a"
)

// memResultCodes is the registry, holding the rows a real import would.
type memResultCodes struct{ rows map[string][]resultcode.Entry }

func (m memResultCodes) List(context.Context, string) ([]resultcode.Entry, error) { return nil, nil }
func (m memResultCodes) ForCode(_ context.Context, _ string, code string) ([]resultcode.Entry, error) {
	return m.rows[code], nil
}
func (m memResultCodes) Import(context.Context, string, string, []resultcode.Entry) (resultcode.ImportResult, error) {
	return resultcode.ImportResult{}, nil
}

// fakeNexus answers login and /subscriber/sim with a scripted sequence.
type fakeNexus struct {
	mu        sync.Mutex
	logins    int
	token     string
	rejectNow bool // answer the next business call 401, as an expired token would be
	answers   []string
	txnIDs    []string
	authSeen  []string

	// Transport behaviours for the X03/X06/X07 tests. Each applies to
	// /subscriber/sim after the request has been read, i.e. once Nexus has it.
	hang        time.Duration // receive the request, then answer only after this
	bareStatus  int           // answer this HTTP status with no body
	refuseLogin bool          // the password was changed at Nexus; ours is stale
	delay       time.Duration // take this long before answering /subscriber/sim normally
	gotSim      chan struct{} // signalled when an activation arrives (optional)
	loginTries  int
}

// received is how many business requests reached Nexus.
func (f *fakeNexus) received() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.txnIDs)
}

func (f *fakeNexus) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/subscriber/sim" {
			f.mu.Lock()
			delay, got := f.delay, f.gotSim
			f.mu.Unlock()
			if got != nil {
				got <- struct{}{}
			}
			if delay > 0 {
				time.Sleep(delay) // Nexus still working; the caller may leave meanwhile
			}
		}
		f.mu.Lock()
		hang := time.Duration(0)
		defer func() {
			f.mu.Unlock()
			// Held after the request is recorded and outside the lock, so a
			// timed-out caller can still read what Nexus received.
			if hang > 0 {
				select {
				case <-time.After(hang):
				case <-r.Context().Done():
				}
			}
		}()

		switch r.URL.Path {
		case "/auth/login":
			var creds map[string]string
			_ = json.Unmarshal(body, &creds)
			f.loginTries++
			if f.refuseLogin || creds["username"] != nexusUser || creds["password"] != nexusPassword {
				// The pre-fix behaviour: a credential stored without its login.
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			f.logins++
			f.token = "tok-" + itoa(f.logins)
			_, _ = w.Write([]byte(`{"message":"Login Success","token":"` + f.token + `"}`))

		case "/subscriber/sim":
			auth := r.Header.Get("Authorization")
			f.authSeen = append(f.authSeen, auth)
			if f.rejectNow || auth != "Bearer "+f.token {
				f.rejectNow = false
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			var sent map[string]string
			if err := json.Unmarshal(body, &sent); err != nil {
				t.Errorf("activation body is not JSON: %s", body)
			}
			f.txnIDs = append(f.txnIDs, sent["partnerTransactionId"])
			if f.hang > 0 {
				hang = f.hang
				return
			}
			if f.bareStatus != 0 {
				w.WriteHeader(f.bareStatus)
				return
			}
			answer := f.answers[0]
			f.answers = f.answers[1:]
			_, _ = w.Write([]byte(answer))

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

// nexusHarness is a registered, credentialed, ACTIVE Nexus connector in front of
// a fake Nexus answering the given bodies in order.
type nexusHarness struct {
	s           *stack
	nexus       *fakeNexus
	gateway     invocationUC.Usecase
	connectorID string
}

func newNexusHarness(t *testing.T, answers []string, registerRetryable bool, opts func(*invocationUC.Options)) *nexusHarness {
	t.Helper()
	nexus := &fakeNexus{answers: answers}
	// TLS: credential validation refuses a plain-HTTP login URL.
	server := httptest.NewTLSServer(nexus.handler(t))
	t.Cleanup(server.Close)

	s := newStack(t, server.URL)
	codes := memResultCodes{rows: map[string][]resultcode.Entry{
		"100": {{Code: "100", Class: resultcode.ClassSuccess, Severity: resultcode.SeverityInfo, IsActive: true, Message: "Success"}},
		"GENS-0013": {{Code: "GENS-0013", Class: resultcode.ClassBusinessRejection, Severity: resultcode.SeverityError,
			IsActive: true, Message: "Invalid MSISDN", ActionToFix: "Verify the MSISDN in the request"}},
		"GENS-0268": {{Code: "GENS-0268", Class: resultcode.ClassSuccess, Severity: resultcode.SeverityWarning,
			IsActive: true, Message: "Default brand set"}},
		"GENS-0403": {{Code: "GENS-0403", Class: resultcode.ClassTransient, Severity: resultcode.SeverityError,
			IsActive: true, Message: "T-Mobile System Timed out. Please Retry"}},
	}}
	options := invocationUC.Options{
		RequireCertification: true, MaxAttempts: 3,
		Interpreters: map[string]invocationUC.ResponseInterpreter{
			nexusadapter.ProviderName: nexusadapter.NewInterpreter(codes, discardLogger()),
		},
		Tokens:     nexusadapter.GatewayTokens{Provider: nexusadapter.NewTokenProvider(s.vault, server.Client(), discardLogger())},
		VaultMount: "zoikonex",
	}
	if opts != nil {
		opts(&options)
	}
	gateway := invocationUC.NewUsecase(
		s.connectors, s.operations, s.invocations, s.vault, s.dlq,
		invocationUC.NewRateLimiter(), server.Client(), discardLogger(), options, nextID,
	)

	ctx := context.Background()
	connectorID := nextID()

	if err := s.connectorUC.RegisterConnector(ctx, connectorUC.RegisterConnectorRequest{
		ConnectorID: connectorID, TenantID: tenantID,
		ConnectorName: "Nexus — Zoiko Mobile", ProviderName: "Nexus", // operator-typed casing must still match
		ConnectorType: "MVNE_PLATFORM", AuthType: "JWT_PASSWORD_GRANT",
		VaultCredentialPath: pendingNexusPath, BaseURL: server.URL, TimeoutMs: 5000,
		TenancyMode: "ZOIKO_MANAGED", ContractingEntity: "Zoiko Tech Inc", CredentialScope: "TENANT",
		FundsFlowMode: "none", MerchantOrPayeeRole: "N-A", RegulatedRole: "none",
		DataProcessingRole: "PROCESSOR", RevenuePresentation: "N-A", ArrangementVersion: "MSA-ZOIKO-2026",
	}); err != nil {
		t.Fatalf("register: %v", err)
	}

	if _, err := s.onboardingUC.SubmitCredential(ctx, onboardingUC.SubmitCredentialRequest{
		ConnectorID: connectorID, Environment: "PRODUCTION", CredentialType: "JWT_PASSWORD_GRANT",
		Material:    domcred.Material{Username: nexusUser, Password: nexusPassword, LoginURL: server.URL + "/auth/login"},
		SubmittedBy: makerID,
	}); err != nil {
		t.Fatalf("submit credential: %v", err)
	}

	op, err := s.capabilityUC.Register(ctx, capabilityUC.RegisterRequest{
		ConnectorID: connectorID, OperationName: "nexus_subscriber_sim",
		HTTPMethod: "PUT", PathTemplate: "/subscriber/sim", IsRetryable: registerRetryable,
	})
	if err != nil {
		t.Fatalf("register operation: %v", err)
	}
	for _, status := range []string{capability.CertSandboxPassed, capability.CertCertified} {
		if _, err := s.capabilityUC.Certify(ctx, op.OperationID, status, approverID, "tested against the fake provider"); err != nil {
			t.Fatalf("certify %s: %v", status, err)
		}
	}
	// Activation governance is covered by TestStripeOnboardingFlow; these tests
	// are about the call path, so the connector is put straight into service.
	s.connectors.mu.Lock()
	s.connectors.byID[connectorID].Status = domconn.StatusActive
	s.connectors.mu.Unlock()

	return &nexusHarness{s: s, nexus: nexus, gateway: gateway, connectorID: connectorID}
}

func (h *nexusHarness) activate(t *testing.T) (*invocationUC.Result, error) {
	t.Helper()
	return h.gateway.Invoke(context.Background(), invocationUC.Request{
		ConnectorID: h.connectorID, Operation: "nexus_subscriber_sim",
		Body: []byte(`{"msisdn":"2065550100","iccid":"8901240180144139000","zip":"98101"}`),
	})
}

func TestNexusOnboardingFlow(t *testing.T) {
	h := newNexusHarness(t, []string{
		// HTTP 200 carrying a T-Mobile refusal.
		`{"subscriber":{"msisdn":"2065550100","result":[{"result":"GENS-0013","resultMsg":"Invalid MSISDN","status":"FAILED"}]}}`,
		// Accepted, not yet applied: the activation callback completes it.
		`{"subscriber":{"msisdn":"2065550100","result":[{"result":"100","status":"INPROGRESS"}]}}`,
		// Applied, with a warning attached.
		`{"result":[{"result":"100","status":"SUCCESS"},{"result":"GENS-0268","resultMsg":"Valid Brand value is not provided, Default brand is set to subscriber"}]}`,
	}, false, nil)
	nexus, s := h.nexus, h.s

	activate := func() *invocationUC.Result {
		t.Helper()
		res, err := h.activate(t)
		if err != nil {
			t.Fatalf("invoke: %v", err)
		}
		return res
	}

	// ── 1. HTTP 200 + GENS-0013 is a refusal, not a success ──────────────────
	res := activate()
	if res.Outcome != dominv.OutcomeProviderRejected || res.ProviderCode != "GENS-0013" ||
		res.ActionToFix != "Verify the MSISDN in the request" {
		t.Fatalf("a refused activation was not recorded as one: %+v", res)
	}
	if nexus.logins != 1 {
		t.Fatalf("expected one login with the submitted credential, got %d", nexus.logins)
	}

	// ── 2. 100 INPROGRESS is pending ────────────────────────────────────────
	res = activate()
	if res.Outcome != dominv.OutcomePending {
		t.Fatalf("100/INPROGRESS should be PENDING, got %+v", res)
	}
	if nexus.logins != 1 {
		t.Fatalf("the token should be reused, but %d logins happened", nexus.logins)
	}

	// ── 3. An expired token is renewed once, and the call goes through ──────
	nexus.mu.Lock()
	nexus.rejectNow = true
	nexus.mu.Unlock()
	res = activate()
	if res.Outcome != dominv.OutcomeSuccess || len(res.WarningCodes) != 1 || res.WarningCodes[0] != "GENS-0268" {
		t.Fatalf("expected success with GENS-0268 after re-login, got %+v", res)
	}
	if nexus.logins != 2 {
		t.Fatalf("a 401 should trigger exactly one re-login, got %d logins", nexus.logins)
	}

	// ── Every request carried its own transaction id, and the ledger has it ──
	seen := map[string]bool{}
	for _, id := range nexus.txnIDs {
		if id == "" || seen[id] {
			t.Fatalf("partnerTransactionId missing or reused across requests: %v", nexus.txnIDs)
		}
		seen[id] = true
	}
	recs := s.invocations.records
	if len(recs) != 3 {
		t.Fatalf("expected 3 ledger rows, got %d", len(recs))
	}
	if recs[0].ProviderResultCode != "GENS-0013" || recs[0].Outcome != dominv.OutcomeProviderRejected ||
		!seen[recs[0].ProviderTransactionID] {
		t.Fatalf("ledger row does not record what Nexus said: %+v", recs[0])
	}
}

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// The reviewer's scenario: an operator registers the activation as retryable.
// The catalogue says it is a write, so a T-Mobile timeout must be attempted once,
// recorded OUTCOME_UNKNOWN and never dead-lettered for replay — a second attempt
// would allocate a second number, since Nexus does not deduplicate.
func TestNexusWriteIsNeverRetriedEvenIfRegisteredRetryable(t *testing.T) {
	timeout := `{"result":[{"result":"GENS-0403","resultMsg":"T-Mobile System Timed out. Please Retry"}]}`
	h := newNexusHarness(t, []string{timeout, timeout, timeout}, true, nil)
	// A policy that would retry, so the test fails if anything lets it.
	h.s.connectors.mu.Lock()
	h.s.connectors.byID[h.connectorID].RetryPolicy = &domconn.RetryPolicy{MaxAttempts: 3, BackoffType: "FIXED"}
	h.s.connectors.mu.Unlock()

	res, err := h.activate(t)
	if err != nil {
		t.Fatalf("invoke: %v", err)
	}
	if res.Attempts != 1 || len(h.nexus.txnIDs) != 1 {
		t.Fatalf("a write was attempted %d times (%d reached Nexus)", res.Attempts, len(h.nexus.txnIDs))
	}
	if res.Outcome != dominv.OutcomeOutcomeUnknown {
		t.Fatalf("a timed-out write must be OUTCOME_UNKNOWN, got %s", res.Outcome)
	}
	if res.DLQID != "" {
		t.Fatal("a write was dead-lettered for replay")
	}
}

// A connector whose credential path is not the one derived for it must not log
// in with whatever that path holds — it could be another tenant's account.
func TestNexusLoginRefusesAForeignCredentialPath(t *testing.T) {
	h := newNexusHarness(t, []string{`{"result":[{"result":"100"}]}`}, false, nil)

	h.s.connectors.mu.Lock()
	h.s.connectors.byID[h.connectorID].VaultCredentialPath =
		domcred.VaultPathFor("zoikonex", "33333333-3333-3333-3333-333333333333", h.connectorID, "PRODUCTION")
	h.s.connectors.mu.Unlock()

	if _, err := h.activate(t); err == nil {
		t.Fatal("a connector pointed at another tenant's credential path was allowed to log in")
	}
	if h.nexus.logins != 0 {
		t.Fatalf("%d login(s) were attempted with a foreign credential", h.nexus.logins)
	}
}

// uatHarness is a Nexus connector in UAT on production (ZN-INT-IDD-001 §15):
// SANDBOX status, uat_mode PRODUCTION_TEST_SUBSCRIBERS, guardrails wired, and
// one registered test SIM.
func uatHarness(t *testing.T, answers []string, policies []guardrail.RatePolicy) (*nexusHarness, *memBrandAuthorizations) {
	t.Helper()
	hasher, err := guardrail.NewHasher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	subs := newMemTestSubscribers()
	brands := &memBrandAuthorizations{authorized: map[string]bool{}}
	rates := &memRatePolicies{}
	for _, p := range policies {
		if _, err := rates.Upsert(context.Background(), "", "", p); err != nil {
			t.Fatal(err)
		}
	}
	h := newNexusHarness(t, answers, false, func(o *invocationUC.Options) {
		o.Guardrails = &invocationUC.Guardrails{
			TestSubscribers: subs, RatePolicies: rates, Limiter: &memLimiter{},
			BrandAuthorizations: brands, Hasher: hasher,
		}
	})
	h.s.connectors.mu.Lock()
	c := h.s.connectors.byID[h.connectorID]
	c.Status, c.UATMode = domconn.StatusSandbox, guardrail.UATProductionTestSubscribers
	h.s.connectors.mu.Unlock()

	for _, ref := range []guardrail.SubscriberRef{
		{Type: guardrail.IdentifierMSISDN, Value: "2065550100"},
		{Type: guardrail.IdentifierICCID, Value: "8901240180144139000"},
	} {
		k, _ := hasher.Key(ref)
		if _, err := subs.Add(context.Background(), h.connectorID, "ops", "UAT SIM 1", k, nil); err != nil {
			t.Fatal(err)
		}
	}
	return h, brands
}

func (h *nexusHarness) invoke(ctx context.Context, body string) (*invocationUC.Result, error) {
	return h.gateway.Invoke(ctx, invocationUC.Request{
		ConnectorID: h.connectorID, Operation: "nexus_subscriber_sim", Body: []byte(body),
	})
}

func TestNexusUATOnProductionOnlyTouchesTestSubscribers(t *testing.T) {
	ok := `{"result":[{"result":"100","status":"INPROGRESS"}]}`
	h, _ := uatHarness(t, []string{ok}, nil)
	ctx := context.Background()

	// A real customer's SIM: refused before anything reaches Nexus.
	_, err := h.invoke(ctx, `{"msisdn":"2065559999","iccid":"8901240180144139999","zip":"98101"}`)
	if !errors.Is(err, guardrail.ErrNotATestSubscriber) {
		t.Fatalf("UAT reached a real subscriber: %v", err)
	}
	// One real SIM hidden in an otherwise valid request: refused too.
	_, err = h.invoke(ctx, `{"msisdn":"2065550100","iccid":"8901240180144139000","newIccid":"8901240180144130001"}`)
	if !errors.Is(err, guardrail.ErrNotATestSubscriber) {
		t.Fatalf("a non-test ICCID inside a test call got through: %v", err)
	}
	// A write that names nobody cannot prove it targets a test SIM.
	_, err = h.invoke(ctx, `{"zip":"98101"}`)
	if !errors.Is(err, guardrail.ErrNoSubscriberInCall) {
		t.Fatalf("an untargeted write ran in UAT: %v", err)
	}
	if h.nexus.logins != 0 || len(h.nexus.txnIDs) != 0 {
		t.Fatalf("refused UAT calls reached Nexus (%d logins, %d calls)", h.nexus.logins, len(h.nexus.txnIDs))
	}

	// The registered test SIM goes through — uncertified, because certification
	// is what UAT produces — and is flagged UAT on the ledger.
	res, err := h.invoke(ctx, `{"msisdn":"+1 (206) 555-0100","iccid":"8901240180144139000","zip":"98101"}`)
	if err != nil {
		t.Fatalf("test subscriber refused: %v", err)
	}
	if res.Outcome != dominv.OutcomePending || !res.UAT {
		t.Fatalf("got %+v", res)
	}
	recs := h.s.invocations.records
	if !recs[len(recs)-1].IsUAT {
		t.Fatal("the UAT call was not flagged on the ledger; billing could treat a test activation as a customer's")
	}
}

func TestNexusRatePolicyRefusesBeforeDispatch(t *testing.T) {
	ok := `{"result":[{"result":"100"}]}`
	perSubscriber := guardrail.RatePolicy{
		PolicyName: "provisioning per subscriber", Scope: guardrail.ScopeSubscriber,
		AppliesTo: []string{guardrail.AppliesAnyWrite}, MaxRequests: 1, WindowSeconds: 3600,
		SourceReference: "MVNOC answer #4 (test budget of 1)",
	}
	h, _ := uatHarness(t, []string{ok, ok}, []guardrail.RatePolicy{perSubscriber})
	ctx := context.Background()
	body := `{"msisdn":"2065550100","iccid":"8901240180144139000"}`

	if _, err := h.invoke(ctx, body); err != nil {
		t.Fatal(err)
	}
	_, err := h.invoke(ctx, body)
	var refusal *guardrail.Refusal
	if !errors.Is(err, invocationUC.ErrRateLimited) || !errors.As(err, &refusal) || refusal.RetryAfter <= 0 {
		t.Fatalf("the second call for the subscriber should be refused with a retry-after: %v", err)
	}
	if len(h.nexus.txnIDs) != 1 {
		t.Fatalf("a rate-limited call reached Nexus (%d calls)", len(h.nexus.txnIDs))
	}
}

func TestNexusSubBrandNeedsCarrierApproval(t *testing.T) {
	ok := `{"result":[{"result":"100"}]}`
	h, brands := uatHarness(t, []string{ok}, nil)
	subBrand := "44444444-4444-4444-8444-444444444444"
	ctx := context.WithValue(context.Background(), postgres.BrandIDKey, subBrand)
	body := `{"msisdn":"2065550100","iccid":"8901240180144139000"}`

	if _, err := h.invoke(ctx, body); !errors.Is(err, guardrail.ErrBrandNotAuthorized) {
		t.Fatalf("a sub-brand without T-Mobile reseller approval provisioned: %v", err)
	}
	brands.authorized[subBrand] = true
	if _, err := h.invoke(ctx, body); err != nil {
		t.Fatalf("an approved sub-brand was refused: %v", err)
	}
}

// Q7 on the raw /invoke path: in UAT on production a device lookup is refused
// before any credential, login or dispatch — under the catalogue name and under
// an operator's own name for the same endpoint, and even when the body also
// names a registered test SIM. Subscriber reads and non-UAT device lookups are
// unchanged.
func TestNexusUATRefusesDeviceLookupsBeforeDispatch(t *testing.T) {
	h, _ := uatHarness(t, nil, nil)
	ctx := context.Background()
	register := func(name, path string) *capability.Operation {
		op, err := h.s.capabilityUC.Register(ctx, capabilityUC.RegisterRequest{
			ConnectorID: h.connectorID, OperationName: name,
			HTTPMethod: "POST", PathTemplate: path, IsRetryable: true,
		})
		if err != nil {
			t.Fatalf("register %s: %v", name, err)
		}
		return op
	}
	deviceOp := register("nexus_device_info", "/device/device_info")
	register("ops_device_check", "/device/device_info")
	register("nexus_subscriber_information", "/subscriber/information")
	call := func(op, body string) error {
		_, err := h.gateway.Invoke(ctx, invocationUC.Request{ConnectorID: h.connectorID, Operation: op, Body: []byte(body)})
		return err
	}

	for _, tc := range []struct{ op, body string }{
		{"nexus_device_info", `{"imei":"356938035643809"}`},
		{"ops_device_check", `{"tac":"35693803"}`},
		{"nexus_device_info", `{"imei":"356938035643809","msisdn":"2065550100"}`},
	} {
		if err := call(tc.op, tc.body); !errors.Is(err, invocationUC.ErrUATUnverifiableOperation) {
			t.Fatalf("%s %s: UAT device lookup not refused: %v", tc.op, tc.body, err)
		}
	}
	if h.nexus.logins != 0 {
		t.Fatalf("a refused UAT device lookup reached Nexus (%d logins)", h.nexus.logins)
	}

	// A subscriber read of a registered test SIM still passes the guardrails and
	// is dispatched (the fake answers 404; only the dispatch matters here).
	if err := call("nexus_subscriber_information", `{"msisdn":"2065550100"}`); errors.Is(err, invocationUC.ErrUATUnverifiableOperation) ||
		errors.Is(err, guardrail.ErrNotATestSubscriber) {
		t.Fatalf("a UAT subscriber read of a test SIM was refused: %v", err)
	}
	if h.nexus.logins == 0 {
		t.Fatal("the UAT subscriber read never reached Nexus")
	}

	// Outside UAT, device lookups behave as before.
	for _, status := range []string{capability.CertSandboxPassed, capability.CertCertified} {
		if _, err := h.s.capabilityUC.Certify(ctx, deviceOp.OperationID, status, approverID, "tested against the fake provider"); err != nil {
			t.Fatalf("certify %s: %v", status, err)
		}
	}
	h.s.connectors.mu.Lock()
	h.s.connectors.byID[h.connectorID].Status = domconn.StatusActive
	h.s.connectors.mu.Unlock()
	if err := call("nexus_device_info", `{"imei":"356938035643809"}`); errors.Is(err, invocationUC.ErrUATUnverifiableOperation) {
		t.Fatalf("an ACTIVE connector's device lookup was refused as UAT: %v", err)
	}
	recs := h.s.invocations.records
	if last := recs[len(recs)-1]; last.OperationName != "nexus_device_info" || last.Attempts == 0 || last.IsUAT {
		t.Fatalf("the ACTIVE device lookup was not dispatched as a production call: %+v", last)
	}
}

// A SANDBOX activation request opens UAT and must never put the connector into
// live service. Before 2026-10-21 it certified and activated the connector
// exactly like a production request.
func TestSandboxActivationOpensUATAndNeverGoesLive(t *testing.T) {
	s := newStack(t, "https://nexus.invalid")
	ctx := context.Background()
	connectorID := nextID()
	if err := s.connectorUC.RegisterConnector(ctx, connectorUC.RegisterConnectorRequest{
		ConnectorID: connectorID, TenantID: tenantID, ConnectorName: "Nexus — Zoiko Mobile",
		ProviderName: "nexus", ConnectorType: "MVNE_PLATFORM", AuthType: "JWT_PASSWORD_GRANT",
		VaultCredentialPath: pendingNexusPath, BaseURL: "https://nexus.invalid",
		UATMode: guardrail.UATProductionTestSubscribers,
	}); err != nil {
		t.Fatal(err)
	}
	// MVNOC has no sandbox: the only credential is the production one.
	if _, err := s.onboardingUC.SubmitCredential(ctx, onboardingUC.SubmitCredentialRequest{
		ConnectorID: connectorID, Environment: "PRODUCTION", CredentialType: "JWT_PASSWORD_GRANT",
		Material:    domcred.Material{Username: nexusUser, Password: nexusPassword, LoginURL: "https://nexus.invalid/auth/login"},
		SubmittedBy: makerID,
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := s.onboardingUC.RequestActivation(ctx, connectorID, "SANDBOX", "v1", makerID, "c1"); !errors.Is(err, onboardingUC.ErrNoTestSubscribers) {
		t.Fatalf("UAT was opened with no test SIMs to run it against: %v", err)
	}
	hasher, _ := guardrail.NewHasher([]byte("0123456789abcdef0123456789abcdef"))
	k, _ := hasher.Key(guardrail.SubscriberRef{Type: guardrail.IdentifierMSISDN, Value: "2065550100"})
	if _, err := s.testSubs.Add(ctx, connectorID, "ops", "UAT SIM 1", k, nil); err != nil {
		t.Fatal(err)
	}

	act, err := s.onboardingUC.RequestActivation(ctx, connectorID, "SANDBOX", "v1", makerID, "c2")
	if err != nil {
		t.Fatalf("UAT request with the production credential and a test SIM: %v", err)
	}

	if _, err := s.onboardingUC.RecordQualification(ctx, act.ActivationID, "uat-v1", "sha256:a", true, makerID); !errors.Is(err, onboardingUC.ErrQualificationRecorder) {
		t.Fatalf("the maker qualified their own request: %v", err)
	}
	if _, err := s.onboardingUC.RecordQualification(ctx, act.ActivationID, "", "", true, qualifierID); !errors.Is(err, onboardingUC.ErrQualificationEvidence) {
		t.Fatalf("a qualification with no evidence was accepted: %v", err)
	}
	if _, err := s.onboardingUC.RecordQualification(ctx, act.ActivationID, "uat-v1", "sha256:a", true, qualifierID); err != nil {
		t.Fatal(err)
	}
	required, _ := s.onboardingUC.RequiredApprovals(ctx, connectorID)
	for _, role := range required {
		if _, err := s.onboardingUC.Approve(ctx, act.ActivationID, role, approverFor(role), "APPROVED", ""); err != nil {
			t.Fatalf("approve %s: %v", role, err)
		}
	}
	if _, err := s.onboardingUC.Activate(ctx, act.ActivationID, checkerID); err != nil {
		t.Fatalf("activate: %v", err)
	}

	conn, _ := s.connectors.GetByID(ctx, connectorID)
	if conn.Status != domconn.StatusSandbox {
		t.Fatalf("a SANDBOX activation left the connector %s; it must be SANDBOX, never ACTIVE", conn.Status)
	}
}

// Approvers sign off specific qualification evidence: they cannot approve
// before there is any, and it cannot change after they have.
func TestApprovalsAreBoundToTheQualification(t *testing.T) {
	s := newStack(t, "https://nexus.invalid")
	ctx := context.Background()
	connectorID := nextID()
	if err := s.connectorUC.RegisterConnector(ctx, connectorUC.RegisterConnectorRequest{
		ConnectorID: connectorID, TenantID: tenantID, ConnectorName: "Nexus", ProviderName: "nexus",
		ConnectorType: "MVNE_PLATFORM", AuthType: "JWT_PASSWORD_GRANT", VaultCredentialPath: pendingNexusPath,
		BaseURL: "https://nexus.invalid", UATMode: guardrail.UATProductionTestSubscribers,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.onboardingUC.SubmitCredential(ctx, onboardingUC.SubmitCredentialRequest{
		ConnectorID: connectorID, Environment: "PRODUCTION", CredentialType: "JWT_PASSWORD_GRANT",
		Material:    domcred.Material{Username: nexusUser, Password: nexusPassword, LoginURL: "https://nexus.invalid/auth/login"},
		SubmittedBy: makerID,
	}); err != nil {
		t.Fatal(err)
	}
	hasher, _ := guardrail.NewHasher([]byte("0123456789abcdef0123456789abcdef"))
	k, _ := hasher.Key(guardrail.SubscriberRef{Type: guardrail.IdentifierMSISDN, Value: "2065550100"})
	_, _ = s.testSubs.Add(ctx, connectorID, "ops", "UAT SIM", k, nil)

	act, err := s.onboardingUC.RequestActivation(ctx, connectorID, "SANDBOX", "v1", makerID, "c")
	if err != nil {
		t.Fatal(err)
	}
	required, _ := s.onboardingUC.RequiredApprovals(ctx, connectorID)
	if _, err := s.onboardingUC.Approve(ctx, act.ActivationID, required[0], approverFor(required[0]), "APPROVED", ""); !errors.Is(err, domonb.ErrQualificationNeeded) {
		t.Fatalf("an approval was accepted before any qualification: %v", err)
	}
	if _, err := s.onboardingUC.RecordQualification(ctx, act.ActivationID, "uat", "sha256:D1", true, qualifierID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.onboardingUC.Approve(ctx, act.ActivationID, required[0], approverFor(required[0]), "APPROVED", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.onboardingUC.RecordQualification(ctx, act.ActivationID, "uat", "sha256:D2", true, qualifierID); !errors.Is(err, onboardingUC.ErrQualificationAfterApproval) {
		t.Fatalf("the evidence changed under an existing approval: %v", err)
	}

	// The way out of a request that should not proceed.
	if _, err := s.onboardingUC.Withdraw(ctx, act.ActivationID, "ops", ""); !errors.Is(err, onboardingUC.ErrWithdrawReason) {
		t.Fatalf("withdrawal without a reason: %v", err)
	}
	w, err := s.onboardingUC.Withdraw(ctx, act.ActivationID, "ops", "evidence superseded")
	if err != nil || w.State != domonb.ActWithdrawn {
		t.Fatalf("withdraw: %v %+v", err, w)
	}
}

// UAT cannot be reopened under a live connection.
func TestSandboxRequestRefusedForALiveConnector(t *testing.T) {
	s := newStack(t, "https://nexus.invalid")
	ctx := context.Background()
	connectorID := nextID()
	_ = s.connectorUC.RegisterConnector(ctx, connectorUC.RegisterConnectorRequest{
		ConnectorID: connectorID, TenantID: tenantID, ConnectorName: "Nexus", ProviderName: "nexus",
		ConnectorType: "MVNE_PLATFORM", AuthType: "JWT_PASSWORD_GRANT", VaultCredentialPath: pendingNexusPath,
		BaseURL: "https://nexus.invalid", UATMode: guardrail.UATProductionTestSubscribers,
	})
	s.connectors.mu.Lock()
	s.connectors.byID[connectorID].Status = domconn.StatusActive
	s.connectors.mu.Unlock()
	if _, err := s.onboardingUC.RequestActivation(ctx, connectorID, "SANDBOX", "v1", makerID, "c"); !errors.Is(err, onboardingUC.ErrUATNotFromLive) {
		t.Fatalf("a SANDBOX request was opened on a live connector: %v", err)
	}
}

// The reviewer's probes: identifiers in lists, nested objects, duplicate keys,
// query parameters and unreadable bodies must all be caught in UAT.
func TestUATCannotBeSmuggledPastTheAllowlist(t *testing.T) {
	ok := `{"result":[{"result":"100"}]}`
	h, _ := uatHarness(t, []string{ok}, nil)
	ctx := context.Background()
	test := `"iccid":"8901240180144139000"`

	for name, body := range map[string]string{
		"real MSISDNs in a list":       `{` + test + `,"msisdns":["2065550100","2065559999"]}`,
		"list under the bare key":      `{"msisdn":["2065559999"]}`,
		"object under the key":         `{"msisdn":{"value":"2065559999"}}`,
		"nested batch entries":         `{"subscribers":[{"msisdn":"2065550100"},{"msisdn":"2065559999"}]}`,
		"real number as a JSON number": `{` + test + `,"msisdn":2065559999}`,
	} {
		if _, err := h.invoke(ctx, body); !errors.Is(err, guardrail.ErrNotATestSubscriber) {
			t.Errorf("%s: got %v, want ErrNotATestSubscriber", name, err)
		}
	}
	for name, body := range map[string]string{
		"duplicate key":  `{"partnerTransactionId":"x","msisdn":"2065559999","msisdn":"2065550100"}`,
		"form-encoded":   `msisdn=2065559999`,
		"truncated JSON": `{"msisdn":"2065550100"`,
	} {
		if _, err := h.invoke(ctx, body); !errors.Is(err, invocationUC.ErrUATUnreadableRequest) {
			t.Errorf("%s: got %v, want ErrUATUnreadableRequest", name, err)
		}
	}
	_, err := h.gateway.Invoke(ctx, invocationUC.Request{ConnectorID: h.connectorID, Operation: "nexus_subscriber_sim",
		Body: []byte(`{"msisdn":"2065550100","iccid":"8901240180144139000"}`), Query: map[string]string{"msisdn": "2065559999"}})
	if !errors.Is(err, invocationUC.ErrUATUnreadableRequest) {
		t.Errorf("query parameters in UAT: got %v", err)
	}
	if len(h.nexus.txnIDs) != 0 {
		t.Fatalf("%d smuggled call(s) reached Nexus", len(h.nexus.txnIDs))
	}
}

// ── X03 / X06 / X07 at the gateway: transport failures on a Nexus write ─────
//
// Nexus does not deduplicate writes (MVNOC, 2026-10-21), so what the gateway
// records when a write fails in transit decides whether a customer is
// activated twice. The rule (INT-API-016): if the request may have reached
// Nexus, the outcome is OUTCOME_UNKNOWN and is settled by a status query and
// reconciliation, never by a retry or a DLQ replay; only a failure that proves
// the request never left (no connection) is safe to call a plain failure.
//
// Each harness registers the write as retryable with a retry policy, so any
// path that lets a write be resent fails the test.

func retryingWriteHarness(t *testing.T) *nexusHarness {
	t.Helper()
	h := newNexusHarness(t, nil, true, nil)
	h.s.connectors.mu.Lock()
	h.s.connectors.byID[h.connectorID].RetryPolicy = &domconn.RetryPolicy{MaxAttempts: 3, BackoffType: "FIXED"}
	h.s.connectors.mu.Unlock()
	return h
}

func (h *nexusHarness) assertNotResent(t *testing.T, res *invocationUC.Result) {
	t.Helper()
	if res.Attempts != 1 {
		t.Fatalf("a write was attempted %d times", res.Attempts)
	}
	if res.DLQID != "" || len(h.s.dlq.enqueued) != 0 {
		t.Fatal("a write was dead-lettered for replay")
	}
}

// X03 — timeout after submit. Nexus received the activation and then said
// nothing before the connector timeout.
func TestNexusWriteTimingOutAfterSubmitIsOutcomeUnknown(t *testing.T) {
	h := retryingWriteHarness(t)
	h.s.connectors.mu.Lock()
	h.s.connectors.byID[h.connectorID].TimeoutMs = 100
	h.s.connectors.mu.Unlock()
	h.nexus.mu.Lock()
	h.nexus.hang = 2 * time.Second
	h.nexus.mu.Unlock()

	res, err := h.activate(t)
	if err == nil {
		t.Fatal("a timed-out write returned no error")
	}
	if got := h.nexus.received(); got != 1 {
		t.Fatalf("Nexus received the activation %d times", got)
	}
	if res.Outcome != dominv.OutcomeOutcomeUnknown {
		t.Fatalf("a write that timed out after reaching Nexus must be OUTCOME_UNKNOWN, got %s", res.Outcome)
	}
	h.assertNotResent(t, res)
	rec := h.s.invocations.records[len(h.s.invocations.records)-1]
	if rec.Outcome != dominv.OutcomeOutcomeUnknown || rec.ProviderTransactionID == "" {
		t.Fatalf("the ledger must hold OUTCOME_UNKNOWN with the transaction id a callback or query can settle it by: %+v", rec)
	}
	if !strings.Contains(rec.ErrorSummary, "query provider state before retrying") {
		t.Fatalf("the ledger does not tell the operator what to do: %q", rec.ErrorSummary)
	}
}

// X06 — provider outage, request received. A bare 503 after Nexus read the
// request says nothing about whether the activation was applied.
func TestNexusWriteAnsweredWithABare5xxIsOutcomeUnknown(t *testing.T) {
	h := retryingWriteHarness(t)
	h.nexus.mu.Lock()
	h.nexus.bareStatus = http.StatusServiceUnavailable
	h.nexus.mu.Unlock()

	res, _ := h.activate(t)
	if got := h.nexus.received(); got != 1 {
		t.Fatalf("Nexus received the activation %d times", got)
	}
	if res.Outcome != dominv.OutcomeOutcomeUnknown {
		t.Fatalf("a bare 503 on a write must be OUTCOME_UNKNOWN, got %s", res.Outcome)
	}
	h.assertNotResent(t, res)
}

// X06 — provider outage, nothing listening. A refused connection proves the
// request never left, so this is a plain transport failure, not an unknown
// outcome: no reconciliation exception is owed for it. It is still not resent.
func TestNexusWriteWithNoConnectionIsAKnownFailure(t *testing.T) {
	h := retryingWriteHarness(t)
	// Login still works (it is a different host in production too); the
	// business endpoint is down.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := "https://" + ln.Addr().String()
	_ = ln.Close()
	h.s.connectors.mu.Lock()
	h.s.connectors.byID[h.connectorID].BaseURL = dead
	h.s.connectors.mu.Unlock()

	res, err := h.activate(t)
	if err == nil {
		t.Fatal("a call to a dead endpoint returned no error")
	}
	if res.Outcome != dominv.OutcomeTransportError {
		t.Fatalf("a refused connection proves nothing was sent; want TRANSPORT_ERROR, got %s", res.Outcome)
	}
	h.assertNotResent(t, res)
}

// X07 — credential failure. The partner password was rotated at Nexus but not
// in the vault (INT-LCM-005). The call is refused before any business request,
// is not retried, and the ledger row matches the pattern the G7 credential
// alert counts (RUNBOOK §8.6).
func TestNexusStaleCredentialIsRefusedBeforeDispatchAndAlertable(t *testing.T) {
	h := retryingWriteHarness(t)
	h.nexus.mu.Lock()
	h.nexus.refuseLogin = true
	h.nexus.mu.Unlock()

	res, err := h.activate(t)
	if err == nil {
		t.Fatal("a refused login returned no error")
	}
	if got := h.nexus.received(); got != 0 {
		t.Fatalf("%d business request(s) were sent without a valid login", got)
	}
	h.nexus.mu.Lock()
	tries := h.nexus.loginTries
	h.nexus.mu.Unlock()
	if tries != 1 {
		t.Fatalf("a rejected credential was tried %d times; retrying it risks locking the account", tries)
	}
	if res.Outcome != dominv.OutcomeRejected || res.Attempts != 0 {
		t.Fatalf("want REJECTED with no attempts, got %s / %d", res.Outcome, res.Attempts)
	}
	rec := h.s.invocations.records[len(h.s.invocations.records)-1]
	if !likeMatch(rec.ErrorSummary, dominv.LoginFailedPattern) {
		t.Fatalf("ledger summary %q does not match the alert pattern %q", rec.ErrorSummary, dominv.LoginFailedPattern)
	}
	if strings.Contains(rec.ErrorSummary, nexusPassword) {
		t.Fatal("the password reached the ledger")
	}
}

// likeMatch evaluates a SQL LIKE pattern using only % (what the alert query uses).
func likeMatch(s, pattern string) bool {
	parts := strings.Split(pattern, "%")
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	for i, p := range parts[1:] {
		last := i == len(parts)-2
		if last {
			return strings.HasSuffix(s, p)
		}
		j := strings.Index(s, p)
		if j < 0 {
			return false
		}
		s = s[j+len(p):]
	}
	return true
}

// ── X02 at the gateway: a duplicate command never becomes a second write ────
//
// The HTTP idempotency layer replays only 2xx answers. A Nexus activation
// that came back OUTCOME_UNKNOWN, PENDING or refused is therefore re-sent by
// that layer on a client retry, and Nexus does not deduplicate. The gateway's
// per-key claim (Options.Keys) is what stops it. The SQL claim store is tested
// in invocation/idempotency_db_test.go; these pin the gateway's use of it
// against the KeyStore contract, in CI.

// memKeys follows invocation.KeyStore. Connector ids are tenant-bound, so the
// connector scopes a key here as the tenant does in SQL.
type memKeys struct {
	mu     sync.Mutex
	claims map[string]*dominv.KeyClaim
}

func (m *memKeys) Claim(_ context.Context, connectorID, key, fingerprint string) (*dominv.KeyClaim, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.claims[connectorID+"/"+key]; ok {
		cp := *c
		return &cp, nil
	}
	m.claims[connectorID+"/"+key] = &dominv.KeyClaim{Fingerprint: fingerprint, State: dominv.KeyInFlight}
	return nil, nil
}

func (m *memKeys) Complete(_ context.Context, connectorID, key, invocationID string, resultJSON []byte, errMsg string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.claims[connectorID+"/"+key]
	c.State, c.InvocationID, c.ResultJSON, c.ErrorMessage = dominv.KeyCompleted, invocationID, resultJSON, errMsg
	return nil
}

func (m *memKeys) Release(_ context.Context, connectorID, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.claims, connectorID+"/"+key)
	return nil
}

func keyedHarness(t *testing.T, answers []string) *nexusHarness {
	t.Helper()
	keys := &memKeys{claims: map[string]*dominv.KeyClaim{}}
	return newNexusHarness(t, answers, false, func(o *invocationUC.Options) { o.Keys = keys })
}

const activationBody = `{"msisdn":"2065550100","iccid":"8901240180144139000","zip":"98101"}`

func (h *nexusHarness) activateWithKey(key, body string) (*invocationUC.Result, error) {
	return h.gateway.Invoke(context.Background(), invocationUC.Request{
		ConnectorID: h.connectorID, Operation: "nexus_subscriber_sim", IdempotencyKey: key, Body: []byte(body),
	})
}

func TestNexusRetryAfterOutcomeUnknownIsReplayedNotResent(t *testing.T) {
	timeout := `{"result":[{"result":"GENS-0403","resultMsg":"T-Mobile System Timed out. Please Retry"}]}`
	h := keyedHarness(t, []string{timeout, timeout})

	first, _ := h.activateWithKey("order-1-activate", activationBody)
	if first.Outcome != dominv.OutcomeOutcomeUnknown {
		t.Fatalf("setup: want OUTCOME_UNKNOWN, got %s", first.Outcome)
	}
	// Exactly what Nexus's own message invites: "Please Retry".
	again, _ := h.activateWithKey("order-1-activate", activationBody)
	if got := h.nexus.received(); got != 1 {
		t.Fatalf("a retry with the same key reached Nexus: %d activations sent", got)
	}
	if !again.Replayed || again.Outcome != dominv.OutcomeOutcomeUnknown || again.InvocationID != first.InvocationID {
		t.Fatalf("the retry must replay the first answer: %+v", again)
	}
}

// The idempotency key never becomes the transaction id Nexus sees, even when
// the body tries to carry it: the gateway stamps a fresh one, the ledger records
// exactly what was sent (callbacks are matched on it), and a replay of the key
// returns the first answer with nothing sent.
func TestNexusTransactionIDIsFreshAndNeverTheIdempotencyKey(t *testing.T) {
	h := keyedHarness(t, []string{`{"result":[{"result":"100","status":"INPROGRESS"}]}`})
	const key = "order-7-activate"
	body := `{"iccid":"8901240180144139000","zip":"98101","partnerTransactionId":"` + key + `"}`

	first, err := h.activateWithKey(key, body)
	if err != nil {
		t.Fatal(err)
	}
	if first.Outcome != dominv.OutcomePending {
		t.Fatalf("setup: want PENDING, got %s", first.Outcome)
	}
	h.nexus.mu.Lock()
	sent := append([]string(nil), h.nexus.txnIDs...)
	h.nexus.mu.Unlock()
	if len(sent) != 1 || sent[0] == "" || sent[0] == key {
		t.Fatalf("Nexus must receive a fresh transaction id, not the idempotency key: %v", sent)
	}
	recs := h.s.invocations.records
	if len(recs) != 1 || recs[0].ProviderTransactionID != sent[0] {
		t.Fatalf("the ledger must record the id that was sent (%s): %+v", sent[0], recs)
	}

	again, err := h.activateWithKey(key, body)
	if err != nil {
		t.Fatal(err)
	}
	if got := h.nexus.received(); got != 1 {
		t.Fatalf("a replay of the key reached Nexus: %d activations sent", got)
	}
	if !again.Replayed || again.InvocationID != first.InvocationID {
		t.Fatalf("the replay must return the first answer: %+v", again)
	}
}

func TestNexusKeyReusedForADifferentActivationIsRefused(t *testing.T) {
	h := keyedHarness(t, []string{`{"result":[{"result":"100","status":"SUCCESS"}]}`})
	if _, err := h.activateWithKey("order-2-activate", activationBody); err != nil {
		t.Fatal(err)
	}
	other := `{"msisdn":"2065550199","iccid":"8901240180144139001","zip":"98101"}`
	if _, err := h.activateWithKey("order-2-activate", other); !errors.Is(err, invocationUC.ErrIdempotencyKeyReused) {
		t.Fatalf("a key reused for another subscriber: got %v", err)
	}
	if got := h.nexus.received(); got != 1 {
		t.Fatalf("%d activations reached Nexus", got)
	}
}

// A duplicate arriving while the first is still with Nexus is told to query,
// not sent.
func TestNexusDuplicateWhileTheFirstIsInFlightIsNotSent(t *testing.T) {
	h := keyedHarness(t, []string{`{"result":[{"result":"100","status":"SUCCESS"}]}`})
	h.nexus.mu.Lock()
	h.nexus.hang = 300 * time.Millisecond
	h.nexus.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = h.activateWithKey("order-3-activate", activationBody)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for h.nexus.received() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the first activation never reached Nexus")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := h.activateWithKey("order-3-activate", activationBody); !errors.Is(err, invocationUC.ErrIdempotencyInProgress) {
		t.Fatalf("a duplicate during the first call: got %v", err)
	}
	<-done
	if got := h.nexus.received(); got != 1 {
		t.Fatalf("%d activations reached Nexus", got)
	}
}

// A call refused before anything was sent (here: the stale credential of X07)
// frees its key, so the same order can go through once the credential is
// fixed — the key is not burnt by a failure Nexus never saw.
func TestNexusKeyIsFreedWhenNothingWasSent(t *testing.T) {
	h := keyedHarness(t, []string{`{"result":[{"result":"100","status":"SUCCESS"}]}`})
	h.nexus.mu.Lock()
	h.nexus.refuseLogin = true
	h.nexus.mu.Unlock()
	if _, err := h.activateWithKey("order-4-activate", activationBody); err == nil {
		t.Fatal("setup: the refused login should fail the call")
	}

	h.nexus.mu.Lock()
	h.nexus.refuseLogin = false
	h.nexus.mu.Unlock()
	res, err := h.activateWithKey("order-4-activate", activationBody)
	if err != nil || res.Replayed || res.Outcome != dominv.OutcomeSuccess {
		t.Fatalf("after the credential is fixed the order should go through: %+v %v", res, err)
	}
	if got := h.nexus.received(); got != 1 {
		t.Fatalf("%d activations reached Nexus", got)
	}
}

// ── G8 / X06: a failing carrier suspends the connector ──────────────────────

// T-Mobile timing out (GENS-0403, TRANSIENT) on every activation is a failing
// provider, even though Nexus answers HTTP 200. After the breaker's minimum
// sample the connector is suspended: the next activation is refused with
// nothing sent, and its idempotency key is freed so the same order can go
// through once the carrier recovers.
func TestNexusCarrierTimeoutsSuspendTheConnectorAndFreeTheKey(t *testing.T) {
	timeout := `{"result":[{"result":"GENS-0403","resultMsg":"T-Mobile System Timed out. Please Retry"}]}`
	answers := make([]string, 10)
	for i := range answers {
		answers[i] = timeout
	}
	keys := &memKeys{claims: map[string]*dominv.KeyClaim{}}
	h := newNexusHarness(t, answers, false, func(o *invocationUC.Options) {
		o.Keys = keys
		o.Breakers = domwh.NewBreakerRegistry(10, 50)
	})
	for i := 0; i < len(answers); i++ {
		if _, err := h.activateWithKey("order-"+itoa(i), activationBody); errors.Is(err, invocationUC.ErrProviderSuspended) {
			t.Fatalf("suspended after %d carrier timeouts", i)
		}
	}

	_, err := h.activateWithKey("order-next", activationBody)
	if !errors.Is(err, invocationUC.ErrProviderSuspended) {
		t.Fatalf("after %d carrier timeouts the connector should be suspended, got %v", len(answers), err)
	}
	if got := h.nexus.received(); got != len(answers) {
		t.Fatalf("a suspended activation reached Nexus: %d sent", got)
	}
	keys.mu.Lock()
	_, held := keys.claims[h.connectorID+"/order-next"]
	keys.mu.Unlock()
	if held {
		t.Fatal("the suspended activation kept its key; the order could never be retried")
	}
}

// ── G8 restart / disconnect: an activation already with Nexus is not abandoned ─

// The caller goes away while Nexus is processing the activation — a client
// disconnect, or a deploy cutting the HTTP drain short. Nexus then applies it.
// The gateway must record what Nexus said (SUCCESS, with its transaction id),
// not OUTCOME_UNKNOWN, and must record it at all.
func TestNexusActivationIsRecordedWhenTheCallerLeavesMidFlight(t *testing.T) {
	h := newNexusHarness(t, []string{`{"result":[{"result":"100","status":"SUCCESS"}]}`}, false, nil)
	h.nexus.mu.Lock()
	h.nexus.delay = 200 * time.Millisecond
	h.nexus.gotSim = make(chan struct{}, 1)
	got := h.nexus.gotSim
	h.nexus.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	type out struct {
		res *invocationUC.Result
		err error
	}
	done := make(chan out, 1)
	go func() {
		res, err := h.gateway.Invoke(ctx, invocationUC.Request{
			ConnectorID: h.connectorID, Operation: "nexus_subscriber_sim", Body: []byte(activationBody),
		})
		done <- out{res, err}
	}()
	select {
	case <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("the activation never reached Nexus")
	}
	cancel()

	o := <-done
	if o.err != nil || o.res.Outcome != dominv.OutcomeSuccess {
		t.Fatalf("Nexus applied the activation; the gateway recorded %+v / %v", o.res, o.err)
	}
	recs := h.s.invocations.records
	last := recs[len(recs)-1]
	if last.Outcome != dominv.OutcomeSuccess || last.ProviderTransactionID == "" {
		t.Fatalf("ledger row does not record the applied activation: %+v", last)
	}
}

// A plan definition names no subscriber and reaches a line only through a later
// subscriber call, which stays confined to test SIMs: UAT lets it through. Any
// other write that names nobody is still refused.
func TestNexusUATAllowsCatalogueWritesOnly(t *testing.T) {
	ok := `{"resultCode":{"code":"00","message":"Success"}}`
	h, _ := uatHarness(t, []string{ok}, nil)
	ctx := context.Background()
	if _, err := h.s.capabilityUC.Register(ctx, capabilityUC.RegisterRequest{
		ConnectorID: h.connectorID, OperationName: "nexus_plan_create",
		HTTPMethod: "PUT", PathTemplate: "/plan/plan_code/{plan_code}",
	}); err != nil {
		t.Fatalf("register plan operation: %v", err)
	}

	_, err := h.gateway.Invoke(ctx, invocationUC.Request{
		ConnectorID: h.connectorID, Operation: "nexus_plan_create",
		PathParams: map[string]string{"plan_code": "ZMTEST1"},
		Body:       []byte(`{"planName":"Test","planType":"MAIN"}`),
	})
	if err != nil {
		t.Fatalf("a plan definition was refused in UAT: %v", err)
	}
	if _, err := h.invoke(ctx, `{"zip":"98101"}`); !errors.Is(err, guardrail.ErrNoSubscriberInCall) {
		t.Fatalf("an untargeted subscriber write ran in UAT: %v", err)
	}
}

// Emergency suspend during UAT (#163): the test traffic is real traffic, so the
// stop must hold for a registered test SIM too, and resuming must not go live.
func TestSuspendStopsUATCallsAndResumeReturnsToSandbox(t *testing.T) {
	h, _ := uatHarness(t, []string{`{"result":[{"result":"100","status":"INPROGRESS"}]}`}, nil)
	call := `{"msisdn":"2065550100","iccid":"8901240180144139000","zip":"98101"}`
	onConnector := func(f func(*domconn.Connector) (*domconn.ConnectorEvent, error)) string {
		h.s.connectors.mu.Lock()
		defer h.s.connectors.mu.Unlock()
		c := h.s.connectors.byID[h.connectorID]
		if _, err := f(c); err != nil {
			t.Fatal(err)
		}
		return c.Status
	}

	onConnector(func(c *domconn.Connector) (*domconn.ConnectorEvent, error) { return c.Suspend("test") })
	if _, err := h.invoke(context.Background(), call); !errors.Is(err, invocationUC.ErrConnectorInactive) {
		t.Fatalf("a suspended connector made a call: %v", err)
	}
	if h.nexus.logins != 0 || h.nexus.received() != 0 {
		t.Fatal("a suspended connector reached Nexus")
	}
	if got := onConnector((*domconn.Connector).Resume); got != domconn.StatusSandbox {
		t.Fatalf("resumed to %s, want SANDBOX", got)
	}
	if _, err := h.invoke(context.Background(), call); err != nil {
		t.Fatalf("the call after resuming failed: %v", err)
	}
}
