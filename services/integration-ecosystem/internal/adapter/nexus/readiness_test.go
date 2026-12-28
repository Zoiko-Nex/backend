package nexus

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestNoGateCanBeReportedPassed is the property this whole file exists for.
//
// A gate is passed by exercising it against the provider and recording evidence.
// Nothing computed from the state of the code can establish that, so the vocabulary
// deliberately has no PASSED value — the strongest thing it can say is
// READY_TO_ASSESS.
func TestNoGateCanBeReportedPassed(t *testing.T) {
	for _, status := range []GateStatus{GateBlocked, GatePartial, GateReady} {
		if strings.Contains(strings.ToUpper(string(status)), "PASS") {
			t.Errorf("%q reads as a pass; no code-computed status may", status)
		}
	}

	for _, gate := range Assess("testdata", CredentialsActive, ConnectorState{}).Gates {
		switch gate.Status {
		case GateBlocked, GatePartial, GateReady:
		default:
			t.Errorf("%s has status %q, which is outside the vocabulary", gate.ID, gate.Status)
		}
	}
}

// TestNexusIsNotActivatable. Every gate has an open blocker today, and the report
// must say so rather than produce a percentage that reads like progress.
func TestNexusIsNotActivatable(t *testing.T) {
	r := Assess("testdata", CredentialsActive, ConnectorState{})

	if r.Activatable {
		t.Fatal("the integration reports itself activatable while gates are open")
	}
	if r.WhyNot == "" {
		t.Fatal("not activatable, but no reason given")
	}
	// The first reason should be the earliest failing gate, so an operator reads
	// the thing to fix first rather than an arbitrary one.
	if !strings.HasPrefix(r.WhyNot, "G1") {
		t.Errorf("WhyNot starts at %q; G1 is open so it should lead", r.WhyNot)
	}
}

// TestEveryGateIsAssessed. A missing gate would silently narrow the report, and
// INT-LCM-004 requires all applicable gates to pass before ACTIVE.
func TestEveryGateIsAssessed(t *testing.T) {
	r := Assess("testdata", CredentialsActive, ConnectorState{})

	want := []string{"G1", "G2", "G3", "G4", "G5", "G6", "G7", "G8"}
	if len(r.Gates) != len(want) {
		t.Fatalf("want %d gates, got %d", len(want), len(r.Gates))
	}
	for i, id := range want {
		if r.Gates[i].ID != id {
			t.Errorf("position %d: want %s, got %s", i, id, r.Gates[i].ID)
		}
		if r.Gates[i].Name == "" {
			t.Errorf("%s has no name", id)
		}
	}
}

// TestEveryOpenGateNamesItsBlocker. A gate that is not ready and cannot say why
// is worse than no report: it looks like diligence.
func TestEveryOpenGateNamesItsBlocker(t *testing.T) {
	for _, gate := range Assess("testdata", CredentialsActive, ConnectorState{}).Gates {
		if gate.Status == GateReady {
			if len(gate.Blockers) != 0 {
				t.Errorf("%s is READY_TO_ASSESS but lists blockers", gate.ID)
			}
			continue
		}
		if len(gate.Blockers) == 0 {
			t.Errorf("%s is %s with no blocker named", gate.ID, gate.Status)
		}
		for _, blocker := range gate.Blockers {
			if len(strings.TrimSpace(blocker)) < 20 {
				t.Errorf("%s has a blocker too terse to act on: %q", gate.ID, blocker)
			}
		}
	}
}

// TestStatusDistinguishesBuiltFromUntouched. Counting blockers said nothing; what
// a reader needs is whether the code-side work exists.
func TestStatusDistinguishesBuiltFromUntouched(t *testing.T) {
	cases := []struct {
		name     string
		done     []string
		blockers []string
		want     GateStatus
	}{
		{"nothing done, blocked", nil, []string{"a blocker"}, GateBlocked},
		{"built, waiting on something external", []string{"work"}, []string{"a blocker"}, GatePartial},
		{"built, nothing blocking", []string{"work"}, nil, GateReady},
		{"nothing done, nothing blocking", nil, nil, GateReady},
		{"built, several blockers", []string{"work"}, []string{"one", "two", "three"}, GatePartial},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := statusFrom(tc.done, tc.blockers); got != tc.want {
				t.Errorf("want %s, got %s", tc.want, got)
			}
		})
	}
}

// TestG2ReflectsCredentialStateRatherThanAssertingIt.
//
// An earlier version hardcoded "both credentials are compromised". That was true
// when written and became wrong the moment they were rotated — and the report had
// no way to tell. A readiness report that states unverifiable facts is the
// hand-maintained status list it exists to replace.
func TestG2ReflectsCredentialStateRatherThanAssertingIt(t *testing.T) {
	cases := map[CredentialState]string{
		CredentialsCompromised: "compromised",
		CredentialsAbsent:      "no active credential",
		CredentialsUnknown:     "not supplied",
	}
	for state, want := range cases {
		joined := strings.ToLower(strings.Join(gateByID(t, Assess("testdata", state, ConnectorState{}), "G2").Blockers, " "))
		if !strings.Contains(joined, want) {
			t.Errorf("%s: G2 does not mention %q — got %q", state, want, joined)
		}
	}

	// A rotated, active credential must stop G2 claiming a compromise.
	active := strings.ToLower(strings.Join(gateByID(t, Assess("testdata", CredentialsActive, ConnectorState{}), "G2").Blockers, " "))
	if strings.Contains(active, "compromised") {
		t.Error("G2 still reports a compromise for an active credential")
	}
	// An active credential does not prove the address: only an answered call does.
	if !strings.Contains(active, "136.114.16.250") {
		t.Error("G2 dropped the egress blocker without a successful call on record")
	}
}

// Both blockers were once fixed text and stayed after they were untrue: live
// lines had been activated while the report said no plan code was registered.
func TestRecordedStateMovesG2AndG4(t *testing.T) {
	at := time.Date(2026, 12, 18, 7, 34, 0, 0, time.UTC)
	g2 := gateByID(t, Assess("testdata", CredentialsActive, ConnectorState{LastProviderSuccess: at}), "G2")
	if g2.Status != GateReady || !strings.Contains(strings.Join(g2.Done, " "), "2026-12-18") {
		t.Errorf("G2 after a successful call = %s %v", g2.Status, g2.Blockers)
	}

	for _, tc := range []struct {
		name          string
		plan, billing int
		blockers      int
		missing       string
	}{
		{"nothing registered", 0, 0, 2, "plan"},
		{"no billing codes", 15, 0, 1, "billing"},
		{"no plan codes", 0, 7, 1, "plan"},
		{"both registered", 15, 7, 0, ""},
	} {
		g4 := gateByID(t, Assess("testdata", CredentialsActive,
			ConnectorState{PlanMappings: tc.plan, BillingMappings: tc.billing}), "G4")
		if len(g4.Blockers) != tc.blockers || (tc.missing != "" && !strings.Contains(g4.Blockers[0], tc.missing)) {
			t.Errorf("%s: G4 blockers = %v", tc.name, g4.Blockers)
		}
	}
}

// TestCompromisedCredentialCitesItsWindow. INT-LCM-005 sets a one-hour
// revocation window, and a blocker that does not say so leaves the urgency to be
// inferred.
func TestCompromisedCredentialCitesItsWindow(t *testing.T) {
	joined := strings.ToLower(strings.Join(
		gateByID(t, Assess("testdata", CredentialsCompromised, ConnectorState{}), "G2").Blockers, " "))
	if !strings.Contains(joined, "int-lcm-005") {
		t.Error("G2 does not cite the requirement that sets the revocation window")
	}
	if !strings.Contains(joined, "1 hour") {
		t.Error("G2 does not state the window")
	}
}

// TestFixtureCountReflectsRealityNotDocumentation. The README must not be
// mistaken for a captured provider response, or G1 would unblock itself by
// having been documented.
func TestFixtureCountReflectsRealityNotDocumentation(t *testing.T) {
	if got := Assess(readmeOnly(t), CredentialsActive, ConnectorState{}).CapturedFixtures; got != 0 {
		t.Fatalf("want 0 captured fixtures, got %d — the README should not count", got)
	}
	if got := Assess("no/such/directory", CredentialsActive, ConnectorState{}).CapturedFixtures; got != 0 {
		t.Errorf("a missing directory reported %d fixtures", got)
	}
}

// TestG1UnblocksAsEvidenceArrives: the report is computed, so capturing fixtures
// and populating the taxonomy must visibly move it.
func TestG1UnblocksAsEvidenceArrives(t *testing.T) {
	before := gateByID(t, Assess(readmeOnly(t), CredentialsActive, ConnectorState{}), "G1")

	// The real corpus: answers captured from Nexus.
	after := gateByID(t, Assess("testdata", CredentialsActive, ConnectorState{}), "G1")

	if len(after.Blockers) >= len(before.Blockers) {
		t.Errorf("capturing fixtures did not reduce G1's blockers: %d before, %d after",
			len(before.Blockers), len(after.Blockers))
	}
	// It must still be open: the taxonomy and the unverified path remain.
	if after.Status == GateReady {
		t.Error("G1 reported ready on fixtures alone, with the taxonomy still unpulled")
	}
}

// TestCoverageFiguresComeFromTheCatalogue rather than being restated, so the
// report cannot disagree with the code it describes.
func TestCoverageFiguresComeFromTheCatalogue(t *testing.T) {
	r := Assess("testdata", CredentialsActive, ConnectorState{})
	coverage := Summarise()

	if r.OperationsCatalogued != coverage.Total {
		t.Errorf("report says %d operations, catalogue has %d", r.OperationsCatalogued, coverage.Total)
	}
	if r.OperationsWithCanonicalContract != coverage.WithCanonical {
		t.Errorf("report says %d canonical, catalogue has %d",
			r.OperationsWithCanonicalContract, coverage.WithCanonical)
	}
	if got := Assess("testdata", CredentialsActive, ConnectorState{ResultCodes: 376}).VerifiedResultCodes; got != 376 {
		t.Errorf("report says %d result codes, the registry has 376", got)
	}
	if r.OperationsWithCanonicalContract >= r.OperationsCatalogued {
		t.Error("the report claims a canonical contract for every operation")
	}
}

// TestReadinessSerialises — it is served over HTTP, and a gate that marshals to
// nothing useful is a report nobody reads.
func TestReadinessSerialises(t *testing.T) {
	encoded, err := json.Marshal(Assess("testdata", CredentialsActive, ConnectorState{}))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	wire := string(encoded)
	for _, want := range []string{"G1", "G8", "why_not", "activatable", "blockers", "verified_result_codes"} {
		if !strings.Contains(wire, want) {
			t.Errorf("the serialised report omits %q", want)
		}
	}
	// No credential material can appear in an operational report.
	for _, leak := range []string{"password", "zoiko_api_user", "driverx_api_user", "Bearer"} {
		if strings.Contains(wire, leak) {
			t.Errorf("the report carries %q", leak)
		}
	}
}

func gateByID(t *testing.T, r Readiness, id string) Gate {
	t.Helper()
	for _, gate := range r.Gates {
		if gate.ID == id {
			return gate
		}
	}
	t.Fatalf("%s not in the report", id)
	return Gate{}
}

// TestImportingResultCodesMovesG1 — the taxonomy blocker is about the
// connector's registry, so importing the reference file must clear it.
func TestImportingResultCodesMovesG1(t *testing.T) {
	empty := gateByID(t, Assess("testdata", CredentialsActive, ConnectorState{}), "G1")
	imported := gateByID(t, Assess("testdata", CredentialsActive, ConnectorState{ResultCodes: 376}), "G1")
	if len(imported.Blockers) != len(empty.Blockers)-1 {
		t.Fatalf("importing result codes should clear exactly one G1 blocker: %d before, %d after",
			len(empty.Blockers), len(imported.Blockers))
	}
}

// TestConfigurationMovesTheGates — rate policies and test subscribers are data,
// so adding them must visibly move G5 and G7.
func TestConfigurationMovesTheGates(t *testing.T) {
	bare := Assess("testdata", CredentialsActive, ConnectorState{})
	configured := Assess("testdata", CredentialsActive, ConnectorState{
		RatePolicies: 2, TestSubscribers: 2, UATMode: "PRODUCTION_TEST_SUBSCRIBERS"})

	for _, id := range []string{"G5", "G7"} {
		before, after := gateByID(t, bare, id), gateByID(t, configured, id)
		if len(after.Blockers) >= len(before.Blockers) {
			t.Errorf("%s: configuring the connector did not clear a blocker (%d before, %d after)",
				id, len(before.Blockers), len(after.Blockers))
		}
	}
}

// The ledger read exists; whether a deployment can use it is configuration, and
// the report must say which, rather than blaming a missing ledger API.
func TestLedgerConfigurationMovesG6(t *testing.T) {
	without := gateByID(t, Assess("testdata", CredentialsActive, ConnectorState{}), "G6")
	with := gateByID(t, Assess("testdata", CredentialsActive, ConnectorState{LedgerReadable: true}), "G6")
	if len(without.Blockers) != 1 || !strings.Contains(without.Blockers[0], "LEDGER_URL") {
		t.Fatalf("unconfigured G6 blockers = %v", without.Blockers)
	}
	if len(with.Blockers) != 0 || with.Status != GateReady {
		t.Fatalf("configured G6 = %s %v", with.Status, with.Blockers)
	}
}

// The breaker was once listed as done on G8 while no provider call went
// through one. It is reported only when the deployment wires it.
func TestProviderBreakerWiringMovesG8(t *testing.T) {
	without := gateByID(t, Assess("testdata", CredentialsActive, ConnectorState{}), "G8")
	with := gateByID(t, Assess("testdata", CredentialsActive, ConnectorState{ProviderBreakerWired: true}), "G8")
	blocked := false
	for _, b := range without.Blockers {
		if strings.Contains(b, "circuit breaker") {
			blocked = true
		}
	}
	if !blocked {
		t.Fatalf("unwired G8 does not name the missing breaker: %v", without.Blockers)
	}
	for _, d := range without.Done {
		if strings.Contains(d, "circuit breaker") {
			t.Fatalf("unwired G8 claims a breaker: %q", d)
		}
	}
	if len(with.Blockers) != 1 {
		t.Fatalf("wired G8 should keep only the provider-exercise blocker: %v", with.Blockers)
	}
}

// A write with no completion deadline is a PENDING invocation nobody would ever
// report, so G6 must name it, and stop naming it once every write has one.
func TestCompletionDeadlinesMoveG6(t *testing.T) {
	base := ConnectorState{LedgerReadable: true}

	none := gateByID(t, Assess("testdata", CredentialsActive, base), "G6")
	if none.Status != GateReady {
		t.Fatalf("with no writes registered G6 = %s %v", none.Status, none.Blockers)
	}

	gap := base
	gap.WriteOperations, gap.WritesWithoutDeadline = 3, []string{"nexus_subscriber_deactivate", "nexus_port_activate"}
	missing := gateByID(t, Assess("testdata", CredentialsActive, gap), "G6")
	if len(missing.Blockers) != 1 || !strings.Contains(missing.Blockers[0], "2 of 3") ||
		!strings.Contains(missing.Blockers[0], "nexus_port_activate, nexus_subscriber_deactivate") {
		t.Fatalf("G6 does not name the writes without a deadline: %v", missing.Blockers)
	}

	set := base
	set.WriteOperations = 3
	covered := gateByID(t, Assess("testdata", CredentialsActive, set), "G6")
	if covered.Status != GateReady || !strings.Contains(strings.Join(covered.Done, "|"), "all 3 registered write operations") {
		t.Fatalf("covered G6 = %s %v %v", covered.Status, covered.Blockers, covered.Done)
	}
}

// A source refused with the right secret is evidence that callbacks are being
// lost; G3 must say so, and must not tell anyone to copy the address.
func TestRefusedCallbackSourcesBlockG3(t *testing.T) {
	base := ConnectorState{CallbackEndpoint: true, CallbackSourceCIDRs: 1, PortOutValidatorWired: true, LineAlertsConfigured: true}
	clean := gateByID(t, Assess("testdata", CredentialsActive, base), "G3")
	refused := base
	refused.CallbackRefusedSources = 2
	got := gateByID(t, Assess("testdata", CredentialsActive, refused), "G3")
	if len(got.Blockers) != len(clean.Blockers)+1 {
		t.Fatalf("refused sources did not add a G3 blocker: %v", got.Blockers)
	}
	last := got.Blockers[len(got.Blockers)-1]
	if !strings.Contains(last, "2 source address") || !strings.Contains(last, "never copy") {
		t.Fatalf("G3 blocker = %q", last)
	}
}

// readmeOnly is a fixture directory holding documentation and nothing captured.
func readmeOnly(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# nothing captured\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Without line alert settings, port-out and SIM-change alerts cannot be sent:
// G3 says so (D08).
func TestMissingLineAlertSettingsBlockG3(t *testing.T) {
	set := ConnectorState{CallbackEndpoint: true, CallbackSourceCIDRs: 1, PortOutValidatorWired: true, LineAlertsConfigured: true}
	unset := set
	unset.LineAlertsConfigured = false
	got := gateByID(t, Assess("testdata", CredentialsActive, unset), "G3")
	if !strings.Contains(strings.Join(got.Blockers, "|"), "line-alert-settings") {
		t.Fatalf("G3 blockers %v", got.Blockers)
	}
	if ok := gateByID(t, Assess("testdata", CredentialsActive, set), "G3"); strings.Contains(strings.Join(ok.Blockers, "|"), "line-alert-settings") {
		t.Fatalf("configured, still blocked: %v", ok.Blockers)
	}
}
