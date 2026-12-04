package manualtask

import (
	"errors"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

func openTask(t *testing.T) *Task {
	t.Helper()
	task, ch, err := Open("task-1", "tn-1", "br-1", "ord-1", "prov-1", "BT_OPS", TypeMobileActivation,
		"GB", "GB", "eu-west-2", "cor-1", "prov-1", "trace-1", "test", "sys", t0)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if ch.Event.EventType != EventCreated || ch.Action.Action != ActionCreated || ch.Action.ToStatus != StatusOpen {
		t.Fatalf("open change = %+v / %+v", ch.Event, ch.Action)
	}
	return task
}

func claimed(t *testing.T, operator string) *Task {
	t.Helper()
	task := openTask(t)
	if _, err := task.Claim(operator, t0); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	return task
}

var goodCompletion = CompletionInput{ProviderReference: "BTOPS-4711", NetworkIdentity: "447700900123"}

func TestOpenValidatesItsInputs(t *testing.T) {
	cases := map[string]struct {
		tenant, ord, prov, supplier, typ, residency, actor string
		want                                               error
	}{
		"tenant":    {"", "o", "p", "BT_OPS", TypeMobileActivation, "r", "a", ErrMissingTenantID},
		"order":     {"t", "", "p", "BT_OPS", TypeMobileActivation, "r", "a", ErrMissingReference},
		"supplier":  {"t", "o", "p", "bt ops", TypeMobileActivation, "r", "a", ErrInvalidSupplierCode},
		"type":      {"t", "o", "p", "BT_OPS", "PORTING", "r", "a", ErrInvalidTaskType},
		"residency": {"t", "o", "p", "BT_OPS", TypeMobileActivation, "", "a", ErrMissingResidency},
		"actor":     {"t", "o", "p", "BT_OPS", TypeMobileActivation, "r", " ", ErrMissingOperator},
	}
	for name, c := range cases {
		_, _, err := Open("", c.tenant, "b", c.ord, c.prov, c.supplier, c.typ, "", "", c.residency, "", "", "", "", c.actor, t0)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
	}
}

func TestEveryLegalTransition(t *testing.T) {
	// OPEN → CLAIMED
	task := openTask(t)
	ch, err := task.Claim("op-1", t0)
	if err != nil || task.Status != StatusClaimed || task.AssignedTo != "op-1" || task.ClaimedAt == nil {
		t.Fatalf("claim: %v %+v", err, task)
	}
	if ch.Event.EventType != EventClaimed || ch.Action.FromStatus != StatusOpen || ch.Action.Actor != "op-1" {
		t.Errorf("claim change %+v %+v", ch.Event, ch.Action)
	}
	// CLAIMED → OPEN (release)
	ch, err = task.Release("op-1", "shift ended", t0)
	if err != nil || task.Status != StatusOpen || task.AssignedTo != "" || task.ClaimedAt != nil {
		t.Fatalf("release: %v %+v", err, task)
	}
	if ch.Event.EventType != EventReleased || ch.Action.Reason != "shift ended" {
		t.Errorf("release change %+v", ch.Action)
	}
	// OPEN → CANCELLED
	if _, err := task.Cancel("sys", "order failed", t0); err != nil || task.Status != StatusCancelled {
		t.Fatalf("cancel open: %v %s", err, task.Status)
	}
	// CLAIMED → CANCELLED
	task = claimed(t, "op-1")
	if _, err := task.Cancel("sys", "order cancelled", t0); err != nil || task.Status != StatusCancelled {
		t.Fatalf("cancel claimed: %v", err)
	}
	if task.ResolvedBy != "sys" || task.ResolvedAt == nil || task.ResolutionReason != "order cancelled" {
		t.Errorf("cancel resolution %+v", task)
	}
	// CLAIMED → COMPLETED
	task = claimed(t, "op-1")
	ch, err = task.Complete("op-1", goodCompletion, "ev-1", "evt-1", t0)
	if err != nil || task.Status != StatusCompleted {
		t.Fatalf("complete: %v", err)
	}
	if task.ResolvedBy != "op-1" || task.ProviderReference != "BTOPS-4711" || task.NetworkIdentity != "447700900123" ||
		task.EvidenceID != "ev-1" || task.EvidenceEventID != "evt-1" || ch.Event.EventType != EventCompleted {
		t.Errorf("complete fields %+v", task)
	}
	// CLAIMED → FAILED
	task = claimed(t, "op-1")
	ch, err = task.Fail("op-1", "number unavailable", "", t0)
	if err != nil || task.Status != StatusFailed || task.ResolutionReason != "number unavailable" || ch.Event.EventType != EventFailed {
		t.Fatalf("fail: %v %+v", err, task)
	}
}

func TestVersionAdvancesOncePerTransition(t *testing.T) {
	task := openTask(t)
	if task.Version != 1 {
		t.Fatalf("new task version %d", task.Version)
	}
	_, _ = task.Claim("op", t0)
	_, _ = task.Release("op", "", t0)
	_, _ = task.Claim("op", t0)
	if task.Version != 4 || task.UpdatedBy != "op" {
		t.Errorf("version %d updated_by %q, want 4/op", task.Version, task.UpdatedBy)
	}
}

func TestIllegalTransitionsAreRejected(t *testing.T) {
	// Complete or fail an OPEN task.
	task := openTask(t)
	if _, err := task.Complete("op", goodCompletion, "ev", "evt", t0); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("complete OPEN: %v", err)
	}
	if _, err := task.Fail("op", "x", "", t0); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("fail OPEN: %v", err)
	}
	if _, err := task.Release("op", "", t0); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("release OPEN: %v", err)
	}
	// Claim a CLAIMED task (concurrent claim).
	task = claimed(t, "op-1")
	if _, err := task.Claim("op-2", t0); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("double claim: %v", err)
	}
	if task.AssignedTo != "op-1" {
		t.Errorf("failed claim changed the assignee to %q", task.AssignedTo)
	}
	// Terminal states accept nothing.
	for _, terminal := range []func() *Task{
		func() *Task {
			x := claimed(t, "op")
			_, _ = x.Complete("op", goodCompletion, "ev", "evt", t0)
			return x
		},
		func() *Task { x := claimed(t, "op"); _, _ = x.Fail("op", "r", "", t0); return x },
		func() *Task { x := openTask(t); _, _ = x.Cancel("sys", "r", t0); return x },
	} {
		x := terminal()
		before := *x
		for name, try := range map[string]func() error{
			"claim":    func() error { _, err := x.Claim("op", t0); return err },
			"release":  func() error { _, err := x.Release("op", "", t0); return err },
			"complete": func() error { _, err := x.Complete("op", goodCompletion, "ev2", "evt2", t0); return err },
			"fail":     func() error { _, err := x.Fail("op", "r", "", t0); return err },
			"cancel":   func() error { _, err := x.Cancel("sys", "r", t0); return err },
		} {
			if err := try(); err == nil {
				t.Errorf("%s from %s succeeded", name, before.Status)
			}
		}
		if x.Status != before.Status || x.Version != before.Version || x.EvidenceID != before.EvidenceID {
			t.Errorf("terminal %s task changed: %+v", before.Status, x)
		}
	}
}

func TestOnlyTheClaimantMayReleaseCompleteOrFail(t *testing.T) {
	task := claimed(t, "op-1")
	if _, err := task.Release("op-2", "", t0); !errors.Is(err, ErrNotAssignee) {
		t.Errorf("release by other: %v", err)
	}
	if _, err := task.Complete("op-2", goodCompletion, "ev", "evt", t0); !errors.Is(err, ErrNotAssignee) {
		t.Errorf("complete by other: %v", err)
	}
	if _, err := task.Fail("op-2", "r", "", t0); !errors.Is(err, ErrNotAssignee) {
		t.Errorf("fail by other: %v", err)
	}
	if task.Status != StatusClaimed || task.Version != 2 {
		t.Errorf("rejected actions changed the task: %+v", task)
	}
}

func TestCompletionValidation(t *testing.T) {
	cases := map[string]struct {
		in   CompletionInput
		want error
	}{
		"missing reference":        {CompletionInput{NetworkIdentity: "447700900123"}, ErrInvalidProviderRef},
		"blank reference":          {CompletionInput{ProviderReference: "  ", NetworkIdentity: "447700900123"}, ErrInvalidProviderRef},
		"reference too long":       {CompletionInput{ProviderReference: strings.Repeat("R", 129), NetworkIdentity: "447700900123"}, ErrInvalidProviderRef},
		"reference control char":   {CompletionInput{ProviderReference: "BT\x00", NetworkIdentity: "447700900123"}, ErrInvalidProviderRef},
		"identity not digits":      {CompletionInput{ProviderReference: "R", NetworkIdentity: "07700 900123"}, ErrInvalidNetworkID},
		"identity too short":       {CompletionInput{ProviderReference: "R", NetworkIdentity: "12345"}, ErrInvalidNetworkID},
		"no identity, none stored": {CompletionInput{ProviderReference: "R"}, ErrMissingNetworkID},
		"notes too long":           {CompletionInput{ProviderReference: "R", NetworkIdentity: "447700900123", OperatorNotes: strings.Repeat("n", 2001)}, ErrInvalidNotes},
		"notes control char":       {CompletionInput{ProviderReference: "R", NetworkIdentity: "447700900123", OperatorNotes: "a\x07b"}, ErrInvalidNotes},
	}
	for name, c := range cases {
		if err := ValidateCompletion(c.in); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
	}
	ok := []CompletionInput{
		{ProviderReference: "BTOPS-1", NetworkIdentity: "+447700900123"},
		{ProviderReference: "BTOPS-1", ExistingNetworkIdentity: "8944000000000000001"},
		{ProviderReference: "BTOPS-1", NetworkIdentity: "8944000000000000001", OperatorNotes: "line 1\nline 2"},
	}
	for _, in := range ok {
		if err := ValidateCompletion(in); err != nil {
			t.Errorf("%+v rejected: %v", in, err)
		}
	}
}

func TestCompletionKeepsTheExistingNetworkIdentity(t *testing.T) {
	task := claimed(t, "op")
	if _, err := task.Complete("op", CompletionInput{ProviderReference: "R", ExistingNetworkIdentity: "8944000000000000001"}, "ev", "evt", t0); err != nil {
		t.Fatal(err)
	}
	if task.NetworkIdentity != "8944000000000000001" {
		t.Errorf("network identity %q", task.NetworkIdentity)
	}
}

func TestCompletionRequiresEvidence(t *testing.T) {
	task := claimed(t, "op")
	if _, err := task.Complete("op", goodCompletion, " ", "evt", t0); !errors.Is(err, ErrMissingEvidence) {
		t.Fatalf("err = %v, want ErrMissingEvidence", err)
	}
	if task.Status != StatusClaimed {
		t.Errorf("task moved to %s without evidence", task.Status)
	}
}

func TestFailureAndCancelRequireAReason(t *testing.T) {
	task := claimed(t, "op")
	if _, err := task.Fail("op", "  ", "", t0); !errors.Is(err, ErrMissingReason) {
		t.Errorf("fail without reason: %v", err)
	}
	if _, err := task.Cancel("sys", "", t0); !errors.Is(err, ErrMissingReason) {
		t.Errorf("cancel without reason: %v", err)
	}
	if _, err := task.Claim("", t0); err == nil {
		t.Error("claim without operator succeeded")
	}
}

func TestEventsCarryNoNotesOrNetworkIdentity(t *testing.T) {
	task := claimed(t, "op")
	ch, err := task.Complete("op", CompletionInput{ProviderReference: "R", NetworkIdentity: "447700900123", OperatorNotes: "called Jane on 07700900123"}, "ev", "evt", t0)
	if err != nil {
		t.Fatal(err)
	}
	ev := *ch.Event
	if ev.ProviderReference != "R" || ev.EvidenceID != "ev" || ev.TenantID != "tn-1" || ev.BrandID != "br-1" || ev.CorrelationID != "cor-1" {
		t.Errorf("event metadata %+v", ev)
	}
	for _, field := range []string{ev.Reason, ev.ProviderReference, ev.Actor, ev.AssignedTo} {
		if strings.Contains(field, "447700900123") || strings.Contains(field, "Jane") {
			t.Errorf("event leaks operator notes or network identity: %+v", ev)
		}
	}
}
