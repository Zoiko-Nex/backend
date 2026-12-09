package transatel

import (
	"os"
	"strings"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// Certification readiness for Zoiko Mobile UK on Transatel (#72): the M01–M09
// brand pack and the X01–X09 cross-cutting pack from the Seven-Brand
// Integration Handoff.
//
// Same rule as the Nexus report: nothing here can mark a test PASSED. A test is
// passed by running it against Transatel and recording evidence against the
// connection. This reports what the code and the connector's own data show is
// in place, and what still blocks each test. Whatever can be read is read
// (implemented operations, API version, fixtures, mappings, credentials) rather
// than written down, so the report cannot drift ahead of the code.

// TestStatus is how far one certification test has got.
type TestStatus string

const (
	// TestBlocked: something is missing; Blockers says what.
	TestBlocked TestStatus = "BLOCKED"
	// TestReady: everything this process can check is in place. Still not
	// passed; that needs a run against Transatel with evidence recorded.
	TestReady TestStatus = "READY_TO_ASSESS"
)

// CertTest is one M- or X-test's computed state.
type CertTest struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Status   TestStatus `json:"status"`
	Blockers []string   `json:"blockers,omitempty"`
	Done     []string   `json:"done,omitempty"`
}

// Credential states, as read by the caller from the connector's credentials.
const (
	CredentialsUnknown     = "UNKNOWN"
	CredentialsAbsent      = "ABSENT"
	CredentialsActive      = "ACTIVE"
	CredentialsCompromised = "COMPROMISED"
)

// State is what the caller read about the connector and the deployment. The
// adapter cannot see the database or the process wiring, so it is told.
type State struct {
	Credentials string
	// PlanMappings and StatusMappings count active entries in active,
	// registered mappings for this connector (INT-ARC-012).
	PlanMappings   int
	StatusMappings int
	// TestSubscribers registered for UAT on this connector.
	TestSubscribers int
	// ProvisioningWritesRouted: the canonical gateway routes provisioning
	// writes (activate, suspend, restore). False until that phase is approved.
	ProvisioningWritesRouted bool
	// ProviderBreakerWired: provider calls pass the per-connector circuit
	// breaker and concurrency bulkhead.
	ProviderBreakerWired bool
}

// Readiness is the whole picture for one Transatel connector.
type Readiness struct {
	Provider         string     `json:"provider"`
	APIVersion       string     `json:"api_version"`
	CapturedFixtures int        `json:"captured_fixtures"`
	Implemented      []string   `json:"implemented_operations"`
	Tests            []CertTest `json:"tests"`
	// Activatable: M01 has nothing blocking it.
	Activatable bool   `json:"activatable"`
	WhyNot      string `json:"why_not,omitempty"`
}

// Supplier answers still open, numbered as in README.md "Questions the UK MVNA
// interface pack must answer".
const (
	qPorting   = "PAC/STAC porting flows unconfirmed for the UK account (README question 6)"
	qSIMSwap   = "SIM-swap authentication rules unconfirmed (README question 7)"
	qUsage     = "usage, roaming and spending-cap interfaces unconfirmed (README question 8)"
	qWebhooks  = "webhook authentication, retry and ordering unconfirmed (README question 9)"
	qIdem      = "whether Transatel deduplicates on externalReference is unconfirmed (README question 10)"
	qESIM      = "eSIM profile operations are not in the canonical contract; needs the UK profile model (README question 5)"
	qWritesOff = "the canonical gateway routes no provisioning write yet (activate/suspend/restore): a separately approved phase"
)

// Assess computes readiness. fixtureDir is where captured Transatel responses
// live; a test points it somewhere empty.
func Assess(fixtureDir string, s State) Readiness {
	implemented := map[pc.Operation]bool{}
	var implementedNames []string
	for _, op := range (&Adapter{}).Operations() {
		implemented[op] = true
		implementedNames = append(implementedNames, string(op))
	}
	fixtures := countFixtures(fixtureDir)

	// Blockers every test shares: nothing can be certified without a real
	// response to test against, an entitled API version and working credentials.
	var common []string
	if apiVersion == "unconfirmed" {
		common = append(common, "API version unconfirmed: the UK MVNA interface pack has not been received")
	}
	if fixtures == 0 {
		common = append(common, "no captured Transatel UK response (testdata/README.md lists what to capture)")
	}
	switch s.Credentials {
	case CredentialsActive:
	case CredentialsCompromised:
		common = append(common, "connector credentials are COMPROMISED: rotate before any test")
	case CredentialsAbsent:
		common = append(common, "no active credentials on the connector")
	default:
		common = append(common, "credential state could not be read")
	}
	if s.TestSubscribers == 0 {
		common = append(common, "no UAT test subscribers registered on the connector")
	}

	writesBlocker := func() []string {
		if s.ProvisioningWritesRouted {
			return nil
		}
		return []string{qWritesOff}
	}
	needOps := func(ops ...pc.Operation) []string {
		var out []string
		for _, op := range ops {
			if !implemented[op] {
				out = append(out, "adapter does not implement "+string(op)+": no evidence of Transatel's shape")
			}
		}
		return out
	}

	tests := []CertTest{
		{ID: "M01", Name: "activate pSIM/eSIM",
			Done: []string{"activation translation: SIM serial in the path, idempotency key as externalReference, answer read as PENDING (not ACTIVE)"},
			Blockers: concat(needOps(pc.OpSIMActivate), writesBlocker(),
				when(s.PlanMappings == 0, "no registered PLAN mapping: activation refuses every product"),
				[]string{qESIM})},
		{ID: "M02", Name: "reject invalid SIM/device",
			Done:     []string{"400/409/422 on a write read as DECLINED with the provider's detail; a bare 404 is not guessed"},
			Blockers: concat(writesBlocker(), []string{"refusal body shapes not captured"})},
		{ID: "M03", Name: "plan change + proration",
			Blockers: []string{"the canonical contract has no plan-change operation", "no evidence of Transatel's plan-change shape"}},
		{ID: "M04", Name: "suspend/restore",
			Blockers: concat(needOps(pc.OpSubscriberSuspend, pc.OpSubscriberRestore), writesBlocker())},
		{ID: "M05", Name: "port-in reject/success",
			Blockers: []string{"the canonical contract has no porting operation", qPorting}},
		{ID: "M06", Name: "protected port-out",
			Blockers: []string{"the canonical contract has no porting operation", qPorting}},
		{ID: "M07", Name: "authenticated SIM swap",
			Blockers: []string{"the canonical contract has no SIM-swap operation", qSIMSwap}},
		{ID: "M08", Name: "usage, roaming and caps",
			Blockers: []string{"no Transatel usage feed or caps operation", qUsage}},
		{ID: "M09", Name: "terminate and number hold",
			Blockers: []string{"the canonical contract has no termination operation"}},

		{ID: "X01", Name: "tenant-leak attempt",
			Done:     []string{"adapter bound per connector; status and plan mappings resolve through the tenant filter"},
			Blockers: []string{"two-tenant isolation test (#71) not run"}},
		{ID: "X02", Name: "duplicate command",
			Done:     []string{"idempotency key required on writes and sent as externalReference"},
			Blockers: concat(writesBlocker(), []string{qIdem})},
		{ID: "X03", Name: "timeout-after-submit",
			Done:     []string{"5xx, timeouts and unreadable 2xx on a write read as OUTCOME_UNKNOWN, never re-sent"},
			Blockers: writesBlocker()},
		{ID: "X04", Name: "duplicate/out-of-order callbacks",
			Blockers: []string{"no Transatel callback parser", qWebhooks}},
		{ID: "X05", Name: "callback forgery",
			Blockers: []string{"no Transatel callback parser", qWebhooks}},
		{ID: "X06", Name: "provider outage and replay",
			Done:     when(s.ProviderBreakerWired, "provider calls pass the circuit breaker and concurrency bulkhead"),
			Blockers: when(!s.ProviderBreakerWired, "provider circuit breaker not wired in this deployment")},
		{ID: "X07", Name: "credential failure",
			Done:     []string{"401/403 read as an authentication failure; OAuth2 client-credentials token handled by the gateway"},
			Blockers: []string{"token endpoint not yet exercised against Transatel"}},
		{ID: "X08", Name: "inventory/usage/charging drift",
			Blockers: concat(when(s.StatusMappings == 0, "no registered STATUS mapping: every line state reads UNKNOWN"),
				[]string{"no Transatel reconciliation source (inventory or usage)"})},
		{ID: "X09", Name: "disaster recovery and alert escalation",
			Done:     []string{"connector alerts and incidents are provider-independent"},
			Blockers: []string{"not yet exercised for a Transatel connector"}},
	}

	for i := range tests {
		tests[i].Blockers = concat(tests[i].Blockers, common)
		tests[i].Status = TestReady
		if len(tests[i].Blockers) > 0 {
			tests[i].Status = TestBlocked
		}
	}

	r := Readiness{
		Provider:         ProviderName,
		APIVersion:       apiVersion,
		CapturedFixtures: fixtures,
		Implemented:      implementedNames,
		Tests:            tests,
	}
	r.Activatable = tests[0].Status == TestReady
	if !r.Activatable {
		r.WhyNot = tests[0].Blockers[0]
	}
	return r
}

func when(cond bool, msg string) []string {
	if cond {
		return []string{msg}
	}
	return nil
}

func concat(parts ...[]string) []string {
	var out []string
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// countFixtures counts captured response files. README.md and anything that is
// not JSON are not fixtures.
func countFixtures(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			n++
		}
	}
	return n
}
