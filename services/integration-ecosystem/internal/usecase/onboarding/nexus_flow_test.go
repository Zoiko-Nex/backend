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
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	nexusadapter "zoikonex/integration-ecosystem/internal/adapter/nexus"
	"zoikonex/integration-ecosystem/internal/domain/capability"
	domconn "zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	dominv "zoikonex/integration-ecosystem/internal/domain/invocation"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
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
}

func (f *fakeNexus) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		body, _ := io.ReadAll(r.Body)

		switch r.URL.Path {
		case "/auth/login":
			var creds map[string]string
			_ = json.Unmarshal(body, &creds)
			if creds["username"] != nexusUser || creds["password"] != nexusPassword {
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
		if _, err := s.capabilityUC.Certify(ctx, op.OperationID, status, approverID); err != nil {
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
