package connector

import (
	"errors"
	"strings"
	"testing"
)

func at(status string) *Connector {
	return &Connector{ConnectorID: "conn-1", TenantID: "tenant-a", Status: status}
}

// TestActivateRefusesAnUncertifiedConnector is the regression test for the
// bypass. Activate() used to accept DRAFT, and POST /v1/connectors/{id}/activate
// was an unscoped route that called it — so the activation-request,
// qualification and maker-checker approval flow could be skipped entirely by one
// call, while the onboarding use case documented itself as "the only path that
// flips a connector to ACTIVE".
func TestActivateRefusesAnUncertifiedConnector(t *testing.T) {
	for _, status := range []string{StatusDraft, StatusContracted, StatusSandbox} {
		t.Run(status, func(t *testing.T) {
			c := at(status)
			if _, err := c.Activate(); !errors.Is(err, ErrNotCertified) {
				t.Fatalf("want ErrNotCertified from %s, got %v", status, err)
			}
			if c.Status != status {
				t.Fatalf("the refused transition still changed the state to %s", c.Status)
			}
		})
	}
}

func TestActivateAcceptsCertifiedAndSuspended(t *testing.T) {
	for _, status := range []string{StatusCertified, StatusSuspended} {
		t.Run(status, func(t *testing.T) {
			c := at(status)
			event, err := c.Activate()
			if err != nil {
				t.Fatalf("activating from %s failed: %v", status, err)
			}
			if c.Status != StatusActive {
				t.Fatalf("want ACTIVE, got %s", c.Status)
			}
			if event.EventType != "ConnectorActivated" {
				t.Errorf("unexpected event %q", event.EventType)
			}
		})
	}
}

func TestActivateRefusesTerminalStates(t *testing.T) {
	for _, status := range []string{StatusArchived, StatusRetired, StatusDecommissioning} {
		t.Run(status, func(t *testing.T) {
			if _, err := at(status).Activate(); err == nil {
				t.Fatalf("a %s connector was activated", status)
			}
		})
	}
}

// TestCertifyRecordsItsEvidence is INT-LCM-004: a CERTIFIED connector carries
// the record of who certified it and when.
func TestCertifyRecordsItsEvidence(t *testing.T) {
	c := at(StatusDraft)
	if _, err := c.Certify("ops.bob@zoikogroup.com"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if c.Status != StatusCertified {
		t.Fatalf("want CERTIFIED, got %s", c.Status)
	}
	if c.CertifiedBy != "ops.bob@zoikogroup.com" {
		t.Errorf("certifier not recorded: %q", c.CertifiedBy)
	}
	if c.CertifiedAt == nil {
		t.Error("certification time not recorded")
	}
}

// TestCertifyCannotReStampALiveConnector: certifying something already ACTIVE
// would let a caller refresh the evidence without any gate having run.
func TestCertifyCannotReStampALiveConnector(t *testing.T) {
	c := at(StatusActive)
	if _, err := c.Certify("ops.bob@zoikogroup.com"); !errors.Is(err, ErrInvalidConnectorState) {
		t.Fatalf("want ErrInvalidConnectorState, got %v", err)
	}
	if c.CertifiedBy != "" {
		t.Error("a refused certification still recorded a certifier")
	}
}

func TestTheHappyPathWalksTheWholeLifecycle(t *testing.T) {
	c := at(StatusDraft)

	steps := []struct {
		name string
		do   func() (*ConnectorEvent, error)
		want string
	}{
		{"contract", c.Contract, StatusContracted},
		{"sandbox", c.EnterSandbox, StatusSandbox},
		{"certify", func() (*ConnectorEvent, error) { return c.Certify("ops.bob@zoikogroup.com") }, StatusCertified},
		{"activate", c.Activate, StatusActive},
		{"suspend", func() (*ConnectorEvent, error) { return c.Suspend("provider incident") }, StatusSuspended},
		{"reactivate", c.Activate, StatusActive},
		{"decommission", func() (*ConnectorEvent, error) { return c.BeginDecommissioning("contract ended") }, StatusDecommissioning},
		{"archive", c.Archive, StatusArchived},
	}
	for _, step := range steps {
		if _, err := step.do(); err != nil {
			t.Fatalf("%s failed: %v", step.name, err)
		}
		if c.Status != step.want {
			t.Fatalf("after %s: want %s, got %s", step.name, step.want, c.Status)
		}
	}
}

// TestSuspensionIsReversibleAndDecommissioningIsNot reflects the shape of
// INT-LCM-001: ACTIVE ↔ SUSPENDED is a loop, everything after it is one way.
func TestSuspensionIsReversibleAndDecommissioningIsNot(t *testing.T) {
	c := at(StatusActive)
	if _, err := c.Suspend("provider incident"); err != nil {
		t.Fatalf("suspend failed: %v", err)
	}
	if _, err := c.Activate(); err != nil {
		t.Fatalf("a suspended connector could not be resumed: %v", err)
	}

	if _, err := c.BeginDecommissioning("contract ended"); err != nil {
		t.Fatalf("decommission failed: %v", err)
	}
	if _, err := c.Activate(); err == nil {
		t.Fatal("a decommissioning connector was brought back to ACTIVE")
	}
	if _, err := c.Archive(); err != nil {
		t.Fatalf("archive failed: %v", err)
	}
	if _, err := c.BeginDecommissioning("again"); err == nil {
		t.Fatal("an archived connector re-entered decommissioning")
	}
}

func TestSuspendThenResumeReturnsToTheSameState(t *testing.T) {
	for _, status := range []string{StatusSandbox, StatusCertified, StatusActive} {
		c := at(status)
		if _, err := c.Suspend("why"); err != nil || c.Status != StatusSuspended {
			t.Fatalf("suspending from %s: status %s, err %v", status, c.Status, err)
		}
		if _, err := c.Suspend("again"); !errors.Is(err, ErrInvalidConnectorState) {
			t.Errorf("a second suspend from %s was permitted", status)
		}
		if status != StatusActive {
			if _, err := c.Activate(); !errors.Is(err, ErrResumeFirst) || c.Status != StatusSuspended {
				t.Fatalf("a connector suspended from %s was activated: status %s, err %v", status, c.Status, err)
			}
		}
		if _, err := c.Resume(); err != nil || c.Status != status || c.SuspendedFrom != "" {
			t.Fatalf("resume to %s: status %s, from %q, err %v", status, c.Status, c.SuspendedFrom, err)
		}
	}
	if _, err := at(StatusSandbox).Resume(); !errors.Is(err, ErrInvalidConnectorState) {
		t.Error("a connector that is not suspended was resumed")
	}
}

func TestSetTimeoutBounds(t *testing.T) {
	c := at(StatusSandbox)
	for _, ms := range []int{0, 999, 50001} {
		if err := c.SetTimeout(ms); !errors.Is(err, ErrTimeoutOutOfRange) {
			t.Errorf("%d ms: got %v", ms, err)
		}
	}
	if err := c.SetTimeout(30000); err != nil || c.TimeoutMs != 30000 {
		t.Fatalf("30000 ms: %v", err)
	}
	if err := c.SetTimeout(30000); !errors.Is(err, ErrTimeoutUnchanged) {
		t.Errorf("same value: got %v", err)
	}
	if err := at(StatusArchived).SetTimeout(30000); !errors.Is(err, ErrInvalidConnectorState) {
		t.Errorf("archived: got %v", err)
	}
}

func TestSuspendRefusesOtherStates(t *testing.T) {
	for _, status := range []string{StatusDraft, StatusContracted, StatusArchived} {
		if _, err := at(status).Suspend("why"); !errors.Is(err, ErrInvalidConnectorState) {
			t.Errorf("suspending a %s connector was permitted", status)
		}
	}
}

// TestTooLongCommercialDetailIsRefusedBeforeTheDatabase. funds_flow_mode is a
// 50-character column; a longer value used to reach the database and come back
// as a 500. Nothing is changed when one field is too long.
func TestTooLongCommercialDetailIsRefusedBeforeTheDatabase(t *testing.T) {
	c := &Connector{}
	long := strings.Repeat("x", 51)
	if err := c.ApplyTopology("", "", "", long, "", "", "", "", ""); !errors.Is(err, ErrTopologyTooLong) {
		t.Fatalf("51-character funds flow: %v", err)
	}
	if c.FundsFlowMode != "" {
		t.Fatalf("a refused value was kept: %q", c.FundsFlowMode)
	}
	if err := c.ApplyTopology("", "", "", strings.Repeat("x", 50), "", "", "", "", ""); err != nil {
		t.Fatalf("50 characters refused: %v", err)
	}
}
