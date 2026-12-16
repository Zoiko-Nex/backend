package transatel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

func best() State {
	return State{
		Credentials: CredentialsActive, PlanMappings: 3,
		TestSubscribers: 2, ProvisioningWritesRouted: true, ProviderBreakerWired: true,
	}
}

func testByID(t *testing.T, r Readiness, id string) CertTest {
	t.Helper()
	for _, c := range r.Tests {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no test %s in report", id)
	return CertTest{}
}

func hasBlocker(c CertTest, substr string) bool {
	for _, b := range c.Blockers {
		if strings.Contains(b, substr) {
			return true
		}
	}
	return false
}

func TestReadinessCoversTheWholePack(t *testing.T) {
	r := Assess(t.TempDir(), best())
	want := []string{"M01", "M02", "M03", "M04", "M05", "M06", "M07", "M08", "M09",
		"X01", "X02", "X03", "X04", "X05", "X06", "X07", "X08", "X09"}
	if len(r.Tests) != len(want) {
		t.Fatalf("got %d tests, want %d", len(r.Tests), len(want))
	}
	for i, id := range want {
		if r.Tests[i].ID != id {
			t.Errorf("test %d = %s, want %s", i, r.Tests[i].ID, id)
		}
	}
}

// Nothing is ready today, whatever the connector's data says: the account's
// permitted APIs are unconfirmed and no response has been captured.
func TestNothingReadyWithoutTheAccount(t *testing.T) {
	r := Assess(t.TempDir(), best())
	for _, c := range r.Tests {
		if c.Status != TestBlocked {
			t.Errorf("%s is %s, want BLOCKED while the account is unconfirmed", c.ID, c.Status)
		}
		if !hasBlocker(c, "may call is unconfirmed") || !hasBlocker(c, "no captured Transatel UK response") {
			t.Errorf("%s does not carry the shared supplier blockers: %v", c.ID, c.Blockers)
		}
	}
	if r.Activatable || r.WhyNot == "" {
		t.Errorf("activatable=%v why_not=%q; want false with a reason", r.Activatable, r.WhyNot)
	}
}

func TestConnectorDataIsRead(t *testing.T) {
	s := best()
	s.PlanMappings, s.TestSubscribers = 0, 0
	s.Credentials = CredentialsCompromised
	s.ProvisioningWritesRouted, s.ProviderBreakerWired = false, false
	r := Assess(t.TempDir(), s)

	m01 := testByID(t, r, "M01")
	for _, want := range []string{"no registered PLAN mapping", "routes no provisioning write", "COMPROMISED", "no UAT test subscribers"} {
		if !hasBlocker(m01, want) {
			t.Errorf("M01 missing blocker %q: %v", want, m01.Blockers)
		}
	}
	if !hasBlocker(testByID(t, r, "X06"), "circuit breaker not wired") {
		t.Errorf("X06 should report the unwired breaker")
	}

	// And the same blockers go away when the data is there.
	r = Assess(t.TempDir(), best())
	if hasBlocker(testByID(t, r, "M01"), "PLAN mapping") || hasBlocker(testByID(t, r, "M01"), "routes no provisioning write") {
		t.Errorf("M01 still reports data that is present: %v", testByID(t, r, "M01").Blockers)
	}
}

func TestFixturesAreCounted(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"subscriber_get_active.json", "README.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := Assess(dir, best())
	if r.CapturedFixtures != 1 {
		t.Fatalf("captured fixtures = %d, want 1 (README is not a fixture)", r.CapturedFixtures)
	}
	if hasBlocker(r.Tests[0], "no captured Transatel UK response") {
		t.Errorf("fixture present but still reported missing")
	}
}

// The report's per-operation statements (M01 activation, M04 suspend and
// restore, M09 terminate built) are pinned to what the adapter implements. If
// the adapter gains an operation, this fails until the report is updated.
func TestReportMatchesImplementedOperations(t *testing.T) {
	got := (&Adapter{}).Operations()
	want := []pc.Operation{pc.OpSubscriberGet, pc.OpSIMActivate,
		pc.OpSubscriberSuspend, pc.OpSubscriberRestore, pc.OpSubscriberTerminate}
	if len(got) != len(want) {
		t.Fatalf("adapter operations changed to %v: update readiness.go M-test statements", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("adapter operations changed to %v: update readiness.go M-test statements", got)
		}
	}
	r := Assess(t.TempDir(), best())
	for _, id := range []string{"M04", "M09"} {
		for _, b := range testByID(t, r, id).Blockers {
			if strings.Contains(b, "does not implement") || strings.Contains(b, "not built yet") {
				t.Errorf("%s still says the operation is missing: %q", id, b)
			}
		}
		if len(testByID(t, r, id).Done) == 0 {
			t.Errorf("%s should say what is built", id)
		}
	}
}
