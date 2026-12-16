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
	// PlanMappings counts active entries in active, registered PLAN mappings
	// for this connector (INT-ARC-012). Line statuses need no mapping: the
	// adapter translates Transatel's fixed status list itself.
	PlanMappings int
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

// Answers still open, numbered as in README.md "Open questions".
const (
	qPermitted = "which Transatel APIs the UK account may call is unconfirmed (README question 1)"
	qESIM      = "eSIM release is in the catalogue (direct invoke); the account's profile delivery and resend rules are unconfirmed (README question 3)"
	qIdem      = "the spec promises no deduplication on externalReference; Transatel's answer is pending (README question 4)"
	qWebhooks  = "event retry and ordering guarantees are unconfirmed (README question 5)"
	qPorting   = "UK porting dates, notifications and PAC/STAC rules need UK Operations sign-off before customer use (README question 6)"
	qSIMSwap   = "SIM-swap authentication rules are a Zoiko decision, not yet made (README question 7)"
	qUsage     = "usage, roaming and spending-cap sources unconfirmed (README question 8)"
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
	// response from our account to test against and working credentials.
	common := []string{qPermitted}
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
				out = append(out, "adapter does not implement "+string(op)+" yet")
			}
		}
		return out
	}

	tests := []CertTest{
		{ID: "M01", Name: "activate pSIM/eSIM",
			Done: []string{"activation translation per the public spec: SIM serial in the path, activated on the account's activation profile, bundle profile required in the PLAN mapping and applied by modify, idempotency key as externalReference, answer read as PENDING (not ACTIVE)"},
			Blockers: concat(needOps(pc.OpSIMActivate), writesBlocker(),
				when(s.PlanMappings == 0, "no registered PLAN mapping: activation refuses every product"),
				[]string{qESIM})},
		{ID: "M02", Name: "reject invalid SIM/device",
			Done:     []string{"400/409/422 on a write read as DECLINED with the RFC 7807 title and detail; SUBSCRIBER_NOT_FOUND read as not found; a 404 read as a wrong path"},
			Blockers: concat(writesBlocker(), []string{"refusals not yet seen from our account"})},
		{ID: "M03", Name: "plan change + proration",
			Done:     []string{"Transatel modify is in the catalogue for direct invoke"},
			Blockers: []string{"the canonical contract has no plan-change operation", "proration is not designed"}},
		{ID: "M04", Name: "suspend/restore",
			Done:     []string{"suspend and reactivate translated per the public spec, addressed by SIM serial, answer read as PENDING until confirmed"},
			Blockers: concat(needOps(pc.OpSubscriberSuspend, pc.OpSubscriberRestore), writesBlocker())},
		{ID: "M05", Name: "port-in reject/success",
			Done:     []string{"UK port-in, date change and cancel in the catalogue; DONE, CANCELED, INVALIDATED and ATTACH/FAILED events complete the request; the ported number must be a test number in UAT"},
			Blockers: []string{"the canonical contract has no porting operation", qPorting}},
		{ID: "M06", Name: "protected port-out",
			Done:     []string{"PAC / STAC issue in the catalogue, the code returned once and never stored; PORT_OUT/VALIDATED events recorded"},
			Blockers: []string{"the canonical contract has no porting operation", qPorting}},
		{ID: "M07", Name: "authenticated SIM swap",
			Done:     []string{"SIM swap in the catalogue; in UAT both the old and the new SIM must be test SIMs"},
			Blockers: []string{"the canonical contract has no SIM-swap operation", qSIMSwap}},
		{ID: "M08", Name: "usage, roaming and caps",
			Blockers: []string{"no Transatel usage feed or caps operation", qUsage}},
		{ID: "M09", Name: "terminate and number hold",
			Done: []string{"terminate translated per the public spec, addressed by SIM serial, answer read as PENDING until confirmed"},
			Blockers: concat(needOps(pc.OpSubscriberTerminate), writesBlocker(),
				[]string{"number hold after termination is not in the public spec: ask Transatel"})},

		{ID: "X01", Name: "tenant-leak attempt",
			Done:     []string{"adapter bound per connector; plan mappings resolve through the tenant filter"},
			Blockers: []string{"two-tenant isolation test (#71) not run"}},
		{ID: "X02", Name: "duplicate command",
			Done:     []string{"idempotency key required on writes and sent as externalReference"},
			Blockers: concat(writesBlocker(), []string{qIdem})},
		{ID: "X03", Name: "timeout-after-submit",
			Done:     []string{"5xx, timeouts and unreadable 2xx on a write read as OUTCOME_UNKNOWN, never re-sent"},
			Blockers: writesBlocker()},
		{ID: "X04", Name: "duplicate/out-of-order callbacks",
			Done:     []string{"events stored before the 204; a redelivered event is acknowledged but not stored or published again; a completing event matches its invocation by transactionId, in either order"},
			Blockers: []string{"no event received from our account yet", qWebhooks}},
		{ID: "X05", Name: "callback forgery",
			Done:     []string{"URL secret, source allowlist and X-TSL-Signature-256 (HMAC-SHA256 of the raw body) all required"},
			Blockers: []string{"no event received from our account yet"}},
		{ID: "X06", Name: "provider outage and replay",
			Done:     when(s.ProviderBreakerWired, "provider calls pass the circuit breaker and concurrency bulkhead"),
			Blockers: when(!s.ProviderBreakerWired, "provider circuit breaker not wired in this deployment")},
		{ID: "X07", Name: "credential failure",
			Done:     []string{"401/403 read as an authentication failure; OAuth2 client-credentials token handled by the gateway"},
			Blockers: []string{"a call with the platform's token not yet made against Transatel (the login itself was accepted 2026-12-17)"}},
		{ID: "X08", Name: "inventory/usage/charging drift",
			Done:     []string{"line statuses translated in the adapter from the public status list"},
			Blockers: []string{"no Transatel reconciliation source (inventory or usage)"}},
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
