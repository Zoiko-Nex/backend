package nexus

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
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
const iddVersion = "0.7.0"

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

func Assess(fixtureDir string, credentials CredentialState) Readiness {
	coverage := Summarise()
	fixtures := countFixtures(fixtureDir)
	verifiedCodes := len(KnownResultCodes())

	r := Readiness{
		IDD:        "ZN-INT-IDD-001",
		IDDVersion: iddVersion,
		Provider:   "nexus",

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
	if fixtures == 0 {
		g1.Blockers = append(g1.Blockers,
			"no provider responses captured — testdata/ is empty, so the contract is unverified")
	}
	if verifiedCodes <= 1 {
		g1.Blockers = append(g1.Blockers,
			"result-code taxonomy not pulled: "+strconv.Itoa(verifiedCodes)+" code verified, so most codes classify as UNMAPPED")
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
	g2.Blockers = append(g2.Blockers,
		"egress from the deployed pods is unconfirmed as 136.114.16.250; anything "+
			"else is refused at T-Mobile's edge regardless of a valid token")
	g2.Status = statusFrom(g2.Done, g2.Blockers)
	r.Gates = append(r.Gates, g2)

	// G3 — Tenancy.
	g3 := Gate{ID: "G3", Name: "Tenancy", Done: []string{
		"outbound resolution is by construction: ZoikoNex initiates, so the tenant is already established",
		"tokens and credentials are keyed per tenant, with tests for cross-tenant isolation",
		"MSISDN and ICCID registered as external identifiers rather than treated as keys",
	}, Blockers: []string{
		"inbound direction undecided: whether Nexus pushes any asynchronous callback " +
			"is unknown, and the answer decides whether §17.1 applies or provisioning " +
			"state must be polled",
	}}
	g3.Status = statusFrom(g3.Done, g3.Blockers)
	r.Gates = append(r.Gates, g3)

	// G4 — Canonical.
	g4 := Gate{ID: "G4", Name: "Canonical conformance", Done: []string{
		"CanonicalProvisioningContract implemented; no provider vocabulary northbound",
		"unrecognised provider status maps to UNKNOWN, never ACTIVE",
		"an unmapped product is refused rather than defaulted",
		"mapping registry implemented: versioned MappingDefinitions with entries, " +
			"registered by a second identity, resolving only when registered (INT-ARC-012)",
	}, Blockers: []string{
		"no plan or feature mappings registered for this connector yet — the " +
			"registry exists and refuses to resolve through an unregistered mapping, " +
			"so an activation still cannot resolve a plan until the T-Mobile plan " +
			"codes are entered and attested",
	}}
	g4.Status = statusFrom(g4.Done, g4.Blockers)
	r.Gates = append(r.Gates, g4)

	// G5 — Reliability.
	g5 := Gate{ID: "G5", Name: "Reliability", Done: []string{
		"retryability derived from effect class; only reads are retryable",
		"uncertain writes classify OUTCOME_UNKNOWN and are never retried automatically",
		"a 5xx on a write is OUTCOME_UNKNOWN, not PROVIDER_UNAVAILABLE",
		"single-flight login prevents a stampede on a cold cache",
	}, Blockers: []string{
		"partnerTransactionId semantics unconfirmed — whether Nexus deduplicates on " +
			"it or merely echoes it decides whether any of the 32 mutating operations " +
			"can ever be retried (INT-API-015)",
	}}
	g5.Status = statusFrom(g5.Done, g5.Blockers)
	r.Gates = append(r.Gates, g5)

	// G6 — Reconciliation.
	g6 := Gate{ID: "G6", Name: "Reconciliation", Done: []string{
		"reconciliation checks defined in ZN-INT-IDD-001 §11",
		"engine implemented: reads the platform and provider legs, records which " +
			"legs it compared, and persists exceptions with materiality and aging",
		"unresolved OUTCOME_UNKNOWN invocations are detected from the platform leg " +
			"alone, so a poll-only integration still surfaces them",
	}, Blockers: []string{
		"the ledger leg is unavailable — it belongs to finance-fabric-ledger and " +
			"needs that domain to expose a read, so a run compares two of three legs " +
			"and is recorded INCOMPLETE_COVERAGE rather than MATCHED (INT-REC-001)",
	}}
	g6.Status = statusFrom(g6.Done, g6.Blockers)
	r.Gates = append(r.Gates, g6)

	// G7 — Operations.
	g7 := Gate{ID: "G7", Name: "Operations", Done: []string{
		"independent disablement available: connection status and kill switch (INT-ARC-003)",
		"this readiness report, computed from code rather than maintained by hand",
		"runbook section in services/integration-ecosystem/RUNBOOK.md",
	}, Blockers: []string{
		"alert thresholds not set: the provider's rate limits are undocumented, so " +
			"there is no number to alert against",
	}}
	g7.Status = statusFrom(g7.Done, g7.Blockers)
	r.Gates = append(r.Gates, g7)

	// G8 — Resilience.
	g8 := Gate{ID: "G8", Name: "Resilience", Done: []string{
		"circuit breaker and per-partner bulkhead available on the connection",
		"token refresh survives a failed login without serving a stale token",
	}, Blockers: []string{
		"dependency-failure and restart behaviour not exercised against the provider",
	}}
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
