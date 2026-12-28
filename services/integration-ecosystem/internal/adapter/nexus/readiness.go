package nexus

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Certification readiness (INT-LCM-004, gate G1–G8).
//
// This computes gate status from the state of the code rather than from anyone's
// recollection of it. That distinction is the point: a readiness report that a
// human maintains by hand drifts, and it drifts optimistically — the direction
// where a gate is marked passed because it was passed once, on a different
// version, against a different provider response.
//
// Nothing here can mark a gate PASSED. A gate is passed by exercising it against
// the provider and recording evidence; the most this can report is that the
// code-side prerequisites are in place and what still blocks it.

// GateStatus is how far a certification gate has got.
type GateStatus string

const (
	// GateBlocked — a prerequisite is missing. The reason says which.
	GateBlocked GateStatus = "BLOCKED"
	// GatePartial — the code-side work is done and something outside the code is
	// still needed: a credential, test data, an answer from the provider.
	GatePartial GateStatus = "PARTIAL"
	// GateReady — everything this process can verify is verified. It is still not
	// PASSED: passing requires evidence recorded against the connection.
	GateReady GateStatus = "READY_TO_ASSESS"
)

// Gate is one certification gate's computed state.
type Gate struct {
	ID     string     `json:"id"`
	Name   string     `json:"name"`
	Status GateStatus `json:"status"`
	// Blockers are what stands between this gate and READY_TO_ASSESS. Empty when
	// the gate is ready.
	Blockers []string `json:"blockers,omitempty"`
	// Done records what has been built, so a reader can tell a gate that is
	// blocked-and-untouched from one that is blocked-but-nearly-there.
	Done []string `json:"done,omitempty"`
}

// Readiness is the whole picture for the Nexus integration.
type Readiness struct {
	IDD        string `json:"idd"`
	IDDVersion string `json:"idd_version"`
	Provider   string `json:"provider"`

	Gates []Gate `json:"gates"`

	// Catalogue coverage, from the catalogue itself.
	OperationsCatalogued            int `json:"operations_catalogued"`
	OperationsWithCanonicalContract int `json:"operations_with_canonical_contract"`
	VerifiedResultCodes             int `json:"verified_result_codes"`
	CapturedFixtures                int `json:"captured_fixtures"`

	// Activatable is the only summary that matters operationally.
	Activatable bool `json:"activatable"`
	// WhyNot states the shortest true reason. Empty only when Activatable.
	WhyNot string `json:"why_not,omitempty"`
}

// iddVersion tracks architecture/idd/ZN-INT-IDD-001-nexus-mvnoc.md. Bumped by
// hand, which is a small inconsistency in a file about not trusting hand-
// maintained state — but the alternative is parsing a markdown table at runtime,
// and a stale version string is a much cheaper error than that.
const iddVersion = "0.22.1"

// Assess computes readiness.
//
// fixtureDir is where captured provider responses live. It is a parameter rather
// than a constant so the operations console can be pointed at the deployed copy
// and a test can point it somewhere empty.
// CredentialState is what the caller knows about the connector's credentials.
//
// Passed in rather than asserted, because this package cannot see them and a
// report that states an unverifiable fact is worse than one admitting it does
// not know.
type CredentialState string

const (
	CredentialsUnknown     CredentialState = "UNKNOWN"
	CredentialsAbsent      CredentialState = "ABSENT"
	CredentialsActive      CredentialState = "ACTIVE"
	CredentialsCompromised CredentialState = "COMPROMISED"
)

// ConnectorState is the connector's own configuration, read by the caller. The
// report cannot see the database, and configuration that is data must be read,
// not assumed.
type ConnectorState struct {
	ResultCodes     int    // active rows in the result-code registry (§8)
	RatePolicies    int    // active rate policies (§9)
	TestSubscribers int    // registered UAT subscribers (§15)
	UATMode         string // connectors.uat_mode
	// Callback endpoint (§7): whether one is active, how many source CIDRs it
	// allows, and whether port-out validation has a validator behind it.
	CallbackEndpoint      bool
	CallbackSourceCIDRs   int
	PortOutValidatorWired bool
	// LineAlertsConfigured: the connector has line alert settings, so port-out
	// and SIM-change customer alerts can be sent (D08, #196).
	LineAlertsConfigured bool
	// CallbackRefusedSources: distinct addresses that presented the endpoint's
	// secret and were refused by its allowlist (provider_callback_refusals).
	CallbackRefusedSources int
	// LedgerReadable: the deployment has LEDGER_URL and LEDGER_SERVICE_TOKEN, so
	// reconciliation can read the ledger leg (§11, G6).
	LedgerReadable bool
	// ProviderBreakerWired: the gateway runs provider calls through the
	// per-connector circuit breaker and concurrency bulkhead (INT-REL-001,
	// INT-API-019). Process wiring, read from the deployment, not assumed.
	ProviderBreakerWired bool
	// WriteOperations is how many registered operations change provider state;
	// WritesWithoutDeadline names those with no completion deadline, whose
	// PENDING invocations reconciliation therefore cannot report (§11, G6).
	WriteOperations       int
	WritesWithoutDeadline []string
	// PlanMappings and BillingMappings count the active entries of registered
	// mappings. An activation needs one of each (INT-ARC-012, G4).
	PlanMappings    int
	BillingMappings int
	// LastProviderSuccess is this connector's newest successful call in the
	// invocation ledger; zero when it has none. Nexus answers only allowlisted
	// addresses, so a success shows the address was accepted at that time (G2).
	LastProviderSuccess time.Time
}

func Assess(fixtureDir string, credentials CredentialState, state ConnectorState) Readiness {
	coverage := Summarise()
	fixtures := countFixtures(fixtureDir)
	verifiedCodes := state.ResultCodes

	r := Readiness{
		IDD:        "ZN-INT-IDD-001",
		IDDVersion: iddVersion,
		Provider:   ProviderName,

		OperationsCatalogued:            coverage.Total,
		OperationsWithCanonicalContract: coverage.WithCanonical,
		VerifiedResultCodes:             verifiedCodes,
		CapturedFixtures:                fixtures,
	}

	// G1 — Contract. Schema, compatibility, mapping, boundary and negative cases.
	g1 := Gate{ID: "G1", Name: "Contract", Done: []string{
		"all " + strconv.Itoa(coverage.Total) + " operations catalogued with method, path and retryability",
		"canonical contract covers " + strconv.Itoa(coverage.WithCanonical) + " operations",
		"contract-test harness and corpus manifest in place",
	}}
	if fixtures > 0 {
		g1.Done = append(g1.Done, strconv.Itoa(fixtures)+" provider responses captured and exercised by the contract test")
	} else {
		g1.Blockers = append(g1.Blockers,
			"no provider responses captured — testdata/ is empty, so the contract is unverified "+
				"(priority 1: GET /result_code/all_result_code_examples, Nexus's own codes beyond 100 and 105)")
	}
	if verifiedCodes == 0 {
		g1.Blockers = append(g1.Blockers,
			"no result codes imported for this connector, so every Nexus answer classifies as UNMAPPED — "+
				"import reference-data/nexus/result-codes.json with POST /v1/connectors/{id}/result-codes/import")
	} else {
		g1.Done = append(g1.Done,
			strconv.Itoa(verifiedCodes)+" result codes in this connector's registry, including MVNOC's T-Mobile GENS table")
	}
	if len(coverage.Unverified) > 0 {
		g1.Blockers = append(g1.Blockers,
			strconv.Itoa(len(coverage.Unverified))+" path(s) unconfirmed against the live spec: "+join(coverage.Unverified))
	}
	g1.Status = statusFrom(g1.Done, g1.Blockers)
	r.Gates = append(r.Gates, g1)

	// G2 — Security.
	g2 := Gate{ID: "G2", Name: "Security", Done: []string{
		"per-tenant credential binding (migration 000019)",
		"token cached per (tenant, connector, environment); no cross-tenant reuse",
		"login failures classified; 4xx never retried",
		"credential material never in an error or a log",
	}}
	// Credential state is not asserted here.
	//
	// An earlier version hardcoded "both credentials are compromised", which was
	// true when written and became wrong the moment they were rotated — and this
	// report had no way to tell. A readiness report that states unverifiable facts
	// is the hand-maintained status list it exists to replace.
	//
	// It comes from recorded credential state instead. Absent that, the gate says
	// the state is unknown rather than guessing in either direction.
	switch credentials {
	case CredentialsCompromised:
		g2.Blockers = append(g2.Blockers,
			"a credential is recorded COMPROMISED — INT-LCM-005 requires revocation "+
				"within 1 hour and nothing should be submitted to Vault until it is rotated")
	case CredentialsAbsent:
		g2.Blockers = append(g2.Blockers,
			"no active credential is recorded for this connector, so nothing can authenticate")
	case CredentialsUnknown:
		g2.Blockers = append(g2.Blockers,
			"credential state was not supplied to this report, so G2 cannot be assessed")
	}
	if state.LastProviderSuccess.IsZero() {
		g2.Blockers = append(g2.Blockers,
			"no successful Nexus call is recorded for this connector, so neither its login nor its "+
				"egress address is proven: MVNOC whitelisted 136.114.16.250 (2026-10-21) and any other "+
				"address is refused at T-Mobile's edge regardless of a valid token")
	} else {
		g2.Done = append(g2.Done, "Nexus accepted this connector's login and egress address: last successful call "+
			state.LastProviderSuccess.UTC().Format(time.DateOnly))
	}
	g2.Status = statusFrom(g2.Done, g2.Blockers)
	r.Gates = append(r.Gates, g2)

	// G3 — Tenancy.
	g3 := Gate{ID: "G3", Name: "Tenancy", Done: []string{
		"outbound resolution is by construction: ZoikoNex initiates, so the tenant is already established",
		"tokens and credentials are keyed per tenant, with tests for cross-tenant isolation",
		"MSISDN and ICCID registered as external identifiers rather than treated as keys",
		"one Nexus account and credential per parent brand (MVNOC, 2026-10-21); sub-brands share their parent's",
		"MVNOC confirmed asynchronous callbacks (async spec v1.6): activation, porting, renewal, " +
			"usage, port-out validation and deactivation, device swap, roaming, SMS reply, batch",
		"a sub-brand's writes are refused unless its carrier authorization (T-Mobile Third-Party " +
			"Reseller approval) is recorded on the connector",
		"Nexus callback receiver implemented for all 13 notification types (async spec v1.6): URL " +
			"secret plus source allowlist, stored before acknowledgement, de-duplicated, and each " +
			"callback completes the invocation it answers",
	}}
	switch {
	case !state.CallbackEndpoint:
		g3.Blockers = append(g3.Blockers,
			"no callback endpoint for this connector: create one (POST /v1/connectors/{id}/callback-endpoints) "+
				"and give MVNOC the URL it returns")
	case state.CallbackSourceCIDRs == 0:
		g3.Blockers = append(g3.Blockers,
			"the callback endpoint allows no source addresses, so every MVNOC callback is refused — "+
				"add the IPs MVNOC sends from to its allowlist")
	}
	if state.CallbackRefusedSources > 0 {
		g3.Blockers = append(g3.Blockers, fmt.Sprintf(
			"%d source address(es) presented this endpoint's secret and were refused by its allowlist "+
				"(GET /v1/connectors/{id}/callback-refusals): MVNOC sending from an address it has not "+
				"given us, or a leaked secret. Confirm each with MVNOC before allowlisting; never copy them",
			state.CallbackRefusedSources))
	}
	if !state.PortOutValidatorWired {
		g3.Blockers = append(g3.Blockers,
			"port-out validation has no validator: customer-account holds no port-out account number/PIN, "+
				"so every validation is answered with the endpoint's fallback code (never 7A) — a customer's "+
				"legitimate port-out cannot complete until one exists")
	}
	if state.LineAlertsConfigured {
		g3.Done = append(g3.Done, "port-out and SIM-change customer alerts have their carrier settings and text")
	} else {
		g3.Blockers = append(g3.Blockers,
			"no line alert settings (PUT /v1/connectors/{id}/line-alert-settings): port-out and SIM-change "+
				"customer alerts are queued but cannot be sent, and each opens an incident (D08)")
	}
	g3.Status = statusFrom(g3.Done, g3.Blockers)
	r.Gates = append(r.Gates, g3)

	// G4 — Canonical.
	g4 := Gate{ID: "G4", Name: "Canonical conformance", Done: []string{
		"CanonicalProvisioningContract implemented; no provider vocabulary northbound",
		"unrecognised provider status maps to UNKNOWN, never ACTIVE",
		"an unmapped product is refused rather than defaulted",
		"mapping registry implemented: versioned MappingDefinitions with entries, " +
			"registered by a second identity, resolving only when registered (INT-ARC-012)",
	}}
	for _, m := range []struct {
		what  string
		count int
	}{{"plan", state.PlanMappings}, {"billing", state.BillingMappings}} {
		if m.count == 0 {
			g4.Blockers = append(g4.Blockers, "no registered "+m.what+" codes for this connector, so every "+
				"activation is refused: enter and register them (POST /v1/connectors/{id}/mappings)")
		} else {
			g4.Done = append(g4.Done, strconv.Itoa(m.count)+" "+m.what+" codes registered")
		}
	}
	g4.Status = statusFrom(g4.Done, g4.Blockers)
	r.Gates = append(r.Gates, g4)

	// G5 — Reliability.
	g5 := Gate{ID: "G5", Name: "Reliability", Done: []string{
		"retryability derived from effect class; only reads are retryable",
		"uncertain writes classify OUTCOME_UNKNOWN and are never retried automatically",
		"a 5xx on a write is OUTCOME_UNKNOWN, not PROVIDER_UNAVAILABLE",
		"single-flight login prevents a stampede on a cold cache",
		"MVNOC confirmed partnerTransactionId is not deduplicated (2026-10-21): writes stay " +
			"non-retryable and every request carries a fresh id",
		"HTTP 200 answers are classified by result code against the connector's registry, " +
			"never recorded as success on the status alone",
	}}
	if state.RatePolicies == 0 {
		g5.Blockers = append(g5.Blockers,
			"no rate policies on this connector, so MVNOC's limits (4 TPS bulk; 20 provisioning calls "+
				"per hour per subscriber, 5 s apart) are not enforced — apply reference-data/nexus/rate-policies.json "+
				"with PUT /v1/connectors/{id}/rate-policies")
	} else {
		g5.Done = append(g5.Done,
			strconv.Itoa(state.RatePolicies)+" rate policies enforced before dispatch, across replicas")
	}
	g5.Status = statusFrom(g5.Done, g5.Blockers)
	r.Gates = append(r.Gates, g5)

	// G6 — Reconciliation.
	g6 := Gate{ID: "G6", Name: "Reconciliation", Done: []string{
		"reconciliation checks defined in ZN-INT-IDD-001 §11",
		"engine implemented: reads the platform and provider legs, records which " +
			"legs it compared, and persists exceptions with materiality and aging",
		"unresolved TIMEOUT and OUTCOME_UNKNOWN invocations, and idempotency claims " +
			"never settled, are detected from the platform leg alone, so a poll-only " +
			"integration still surfaces them",
		"finance-fabric-ledger exposes GET /v1/reconciliation/journal-entries and the " +
			"ledger leg reads it, pairing on correlation_id",
	}}
	if state.LedgerReadable {
		g6.Done = append(g6.Done, "ledger leg configured in this deployment")
	} else {
		g6.Blockers = append(g6.Blockers,
			"LEDGER_URL and LEDGER_SERVICE_TOKEN are not both set in this deployment, so a run "+
				"compares two of three legs and is recorded INCOMPLETE_COVERAGE rather than "+
				"MATCHED (INT-REC-001)")
	}
	switch {
	case state.WriteOperations == 0:
		// Nothing registered can pend; the gap appears when writes are seeded.
	case len(state.WritesWithoutDeadline) > 0:
		g6.Blockers = append(g6.Blockers, fmt.Sprintf(
			"%d of %d registered write operations have no completion deadline, so a write Nexus "+
				"accepted (\"100 INPROGRESS\") whose callback never arrives is never reported: %s. "+
				"Set each from MVNOC's stated completion time (PUT /v1/operations/{id}/completion-deadline)",
			len(state.WritesWithoutDeadline), state.WriteOperations, join(state.WritesWithoutDeadline)))
	default:
		g6.Done = append(g6.Done, fmt.Sprintf(
			"all %d registered write operations have a completion deadline; a PENDING write "+
				"past it is reported P1", state.WriteOperations))
	}
	g6.Status = statusFrom(g6.Done, g6.Blockers)
	r.Gates = append(r.Gates, g6)

	// G7 — Operations.
	g7 := Gate{ID: "G7", Name: "Operations", Done: []string{
		"independent disablement available: connection status and kill switch (INT-ARC-003)",
		"this readiness report, computed from code rather than maintained by hand",
		"runbook section in services/integration-ecosystem/RUNBOOK.md",
		"incidents listed and worked over the API and published through the outbox",
		"connector alerts evaluated every 5 minutes from the invocation ledger: credential " +
			"failure (P1), provider throttling our rate policies allowed (P1), our policies " +
			"refusing at MVNOC's limits (P3), unmapped result codes (P3) — one open incident " +
			"per connector and signal",
	}, Blockers: []string{
		"incidents are published as integration.incident.opened.v1 / status_changed.v1, but no " +
			"on-call integration consumes them yet: an alert nobody is paged for is not yet an alert",
	}}
	switch {
	case state.UATMode != "PRODUCTION_TEST_SUBSCRIBERS":
		g7.Blockers = append(g7.Blockers,
			"uat_mode is not PRODUCTION_TEST_SUBSCRIBERS: MVNOC has no test environment, so UAT must run "+
				"on production confined to registered test SIMs")
	case state.TestSubscribers == 0:
		g7.Blockers = append(g7.Blockers,
			"no UAT test subscribers registered — register Zoiko's inventory SIMs before opening UAT")
	default:
		g7.Done = append(g7.Done,
			"UAT runs on production confined to "+strconv.Itoa(state.TestSubscribers)+
				" registered test subscriber identifiers, flagged UAT on the ledger")
	}
	g7.Status = statusFrom(g7.Done, g7.Blockers)
	r.Gates = append(r.Gates, g7)

	// G8 — Resilience.
	g8 := Gate{ID: "G8", Name: "Resilience", Done: []string{
		"token refresh survives a failed login without serving a stale token",
		"a write interrupted by a process stop leaves its idempotency claim in flight, so it is " +
			"never re-sent; reconciliation reports the unsettled claim as a P1 unresolved outcome " +
			"instead of it being lost",
		"transport failures on a write are OUTCOME_UNKNOWN unless the connection was never " +
			"made, and never re-sent (ZN-INT-IDD-001 Appendix B, X03/X06)",
	}, Blockers: []string{
		"dependency-failure and restart behaviour not exercised against the provider",
	}}
	if state.ProviderBreakerWired {
		g8.Done = append(g8.Done, "provider calls pass a per-connector circuit breaker and "+
			"concurrency bulkhead before dispatch; suspended calls are refused with nothing sent")
	} else {
		g8.Blockers = append(g8.Blockers, "provider calls are not behind a circuit breaker and "+
			"concurrency bulkhead in this deployment (INT-REL-001, INT-API-019)")
	}
	g8.Status = statusFrom(g8.Done, g8.Blockers)
	r.Gates = append(r.Gates, g8)

	// Activatable requires every gate ready. It never returns true today, and
	// saying so plainly is more useful than a percentage.
	r.Activatable = true
	for _, gate := range r.Gates {
		if gate.Status != GateReady {
			r.Activatable = false
			if r.WhyNot == "" {
				r.WhyNot = gate.ID + " " + gate.Name + ": " + gate.Blockers[0]
			}
		}
	}
	return r
}

// countFixtures counts captured provider responses, ignoring documentation.
func countFixtures(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	count := 0
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) == ".md" {
			continue
		}
		count++
	}
	return count
}

// statusFrom decides a gate's status from what is done and what blocks it.
//
// The distinction that matters to a reader is not how many blockers there are —
// counting them says nothing — but whether the code-side work exists. A gate with
// nothing built is BLOCKED; one that is built and waiting on a credential, test
// data or an answer from the provider is PARTIAL.
func statusFrom(done, blockers []string) GateStatus {
	switch {
	case len(blockers) == 0:
		return GateReady
	case len(done) == 0:
		return GateBlocked
	default:
		return GatePartial
	}
}

func join(values []string) string {
	sorted := make([]string, len(values))
	copy(sorted, values)
	sort.Strings(sorted)
	return strings.Join(sorted, ", ")
}
