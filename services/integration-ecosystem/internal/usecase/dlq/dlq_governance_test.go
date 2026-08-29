package dlq

import (
	"context"
	"errors"
	"strings"
	"testing"

	domdlq "zoikonex/integration-ecosystem/internal/domain/dlq"
	"zoikonex/integration-ecosystem/internal/domain/outbox"
)

const (
	maker   = "ops.alice@zoikogroup.com"
	checker = "ops.bob@zoikogroup.com"
)

func goodRequest() ActionRequest {
	return ActionRequest{
		Reason:        "provider outage resolved, replaying the backlog",
		CaseReference: "INC-4471",
		Actor:         maker,
	}
}

func newFixture() (DLQUsecase, *fakeRecords, *fakeActions, *fakeOutbox) {
	records := &fakeRecords{
		record: &domdlq.DLQRecord{
			DLQID: "dlq-1", TenantID: "tenant-a", ConnectorID: "conn-1",
			EventType: "payment.capture.failed.v1", PayloadJSON: "{}",
			Status: domdlq.StatusPending,
		},
	}
	actions := &fakeActions{}
	ob := &fakeOutbox{}
	return NewDLQUsecase(records, actions, ob, inlineTx{}), records, actions, ob
}

// ─── INT-REL-005: reason, case reference, attribution ────────────────────────

func TestReplayRequiresAReasonAndCaseReference(t *testing.T) {
	cases := []struct {
		name string
		req  ActionRequest
		want error
	}{
		{"no reason", ActionRequest{CaseReference: "INC-1", Actor: maker}, domdlq.ErrReasonRequired},
		{"perfunctory reason", ActionRequest{Reason: "fix", CaseReference: "INC-1", Actor: maker}, domdlq.ErrReasonRequired},
		{"whitespace reason", ActionRequest{Reason: strings.Repeat(" ", 20), CaseReference: "INC-1", Actor: maker}, domdlq.ErrReasonRequired},
		{"no case reference", ActionRequest{Reason: "provider outage resolved", Actor: maker}, domdlq.ErrCaseReferenceRequired},
		{"unattributable actor", ActionRequest{Reason: "provider outage resolved", CaseReference: "INC-1", Actor: "unknown"}, domdlq.ErrActorUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			uc, records, _, _ := newFixture()
			if _, err := uc.ReprocessRecord(context.Background(), "dlq-1", tc.req); !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
			if records.updated {
				t.Error("the record was replayed despite the request being refused")
			}
		})
	}
}

func TestReplayRecordsWhoAndWhy(t *testing.T) {
	uc, records, actions, ob := newFixture()

	action, err := uc.ReprocessRecord(context.Background(), "dlq-1", goodRequest())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !records.updated {
		t.Fatal("the record was not replayed")
	}
	if len(actions.recorded) != 1 {
		t.Fatalf("want 1 action row, got %d", len(actions.recorded))
	}

	got := actions.recorded[0]
	if got.ActionType != domdlq.ActionReplay || got.Status != domdlq.ActionExecuted {
		t.Errorf("unexpected action %s/%s", got.ActionType, got.Status)
	}
	if got.RequestedBy != maker || got.CaseReference != "INC-4471" {
		t.Errorf("attribution not carried: by=%q case=%q", got.RequestedBy, got.CaseReference)
	}
	if action.ActionID == "" {
		t.Error("no action id returned to the caller")
	}

	// INT-REL-005: evidence-producing. The event has to answer who authorized
	// it, not only that the status changed.
	if len(ob.messages) != 1 {
		t.Fatalf("want 1 evidence event, got %d", len(ob.messages))
	}
	body := ob.messages[0].PayloadJSON
	for _, want := range []string{maker, "INC-4471", "REPLAY"} {
		if !strings.Contains(body, want) {
			t.Errorf("evidence event does not carry %q: %s", want, body)
		}
	}
}

// ─── INT-REL-006: maker-checker on write-off ─────────────────────────────────

// TestWriteOffDoesNotWriteOffAnything: the request half must leave the record
// alone. It previously abandoned the message on a single unscoped POST.
func TestWriteOffRequestDoesNotAbandonTheRecord(t *testing.T) {
	uc, records, actions, ob := newFixture()

	action, err := uc.RequestWriteOff(context.Background(), "dlq-1", goodRequest())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if action.Status != domdlq.ActionPendingApproval {
		t.Fatalf("want PENDING_APPROVAL, got %s", action.Status)
	}
	if records.updated {
		t.Fatal("the record was written off before anyone approved it")
	}
	if records.record.Status != domdlq.StatusPending {
		t.Fatalf("record status changed to %s on the request half", records.record.Status)
	}
	if len(ob.messages) != 0 {
		t.Error("a write-off event was emitted before approval")
	}
	if len(actions.recorded) != 1 {
		t.Errorf("want the pending action recorded, got %d rows", len(actions.recorded))
	}
}

func TestWriteOffNeedsASecondIdentity(t *testing.T) {
	uc, records, _, ob := newFixture()

	action, err := uc.RequestWriteOff(context.Background(), "dlq-1", goodRequest())
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	// The requester approving their own write-off is the case the CHECK
	// constraint exists for.
	if _, err := uc.ApproveWriteOff(context.Background(), action.ActionID, maker); !errors.Is(err, domdlq.ErrSelfApproval) {
		t.Fatalf("want ErrSelfApproval, got %v", err)
	}
	if records.updated {
		t.Fatal("a self-approved write-off still abandoned the record")
	}
	if len(ob.messages) != 0 {
		t.Fatal("a self-approved write-off emitted an event")
	}

	// A different identity completes it.
	approved, err := uc.ApproveWriteOff(context.Background(), action.ActionID, checker)
	if err != nil {
		t.Fatalf("approval by a second identity failed: %v", err)
	}
	if approved.ApprovedBy != checker || approved.Status != domdlq.ActionExecuted {
		t.Errorf("unexpected approved action: by=%q status=%s", approved.ApprovedBy, approved.Status)
	}
	if records.record.Status != domdlq.StatusWrittenOff {
		t.Fatalf("want the record written off, got %s", records.record.Status)
	}
	if len(ob.messages) != 1 {
		t.Fatalf("want 1 evidence event, got %d", len(ob.messages))
	}
	for _, want := range []string{maker, checker, "INC-4471"} {
		if !strings.Contains(ob.messages[0].PayloadJSON, want) {
			t.Errorf("evidence event does not name %q", want)
		}
	}
}

func TestApprovalNeedsAnAttributableIdentity(t *testing.T) {
	uc, _, _, _ := newFixture()
	action, _ := uc.RequestWriteOff(context.Background(), "dlq-1", goodRequest())

	if _, err := uc.ApproveWriteOff(context.Background(), action.ActionID, "unknown"); !errors.Is(err, domdlq.ErrActorUnknown) {
		t.Fatalf("want ErrActorUnknown, got %v", err)
	}
}

func TestApprovingSomethingNotPendingIsRefused(t *testing.T) {
	uc, _, _, _ := newFixture()
	if _, err := uc.ApproveWriteOff(context.Background(), "no-such-action", checker); !errors.Is(err, domdlq.ErrActionNotPending) {
		t.Fatalf("want ErrActionNotPending, got %v", err)
	}
}

func TestAWriteOffCannotBeApprovedTwice(t *testing.T) {
	uc, _, _, _ := newFixture()
	action, _ := uc.RequestWriteOff(context.Background(), "dlq-1", goodRequest())

	if _, err := uc.ApproveWriteOff(context.Background(), action.ActionID, checker); err != nil {
		t.Fatalf("first approval failed: %v", err)
	}
	if _, err := uc.ApproveWriteOff(context.Background(), action.ActionID, "ops.carol@zoikogroup.com"); !errors.Is(err, domdlq.ErrActionNotPending) {
		t.Fatalf("want ErrActionNotPending on a second approval, got %v", err)
	}
}

// ─── fakes ───────────────────────────────────────────────────────────────────

// inlineTx runs the callback directly. The fakes below are the unit under test's
// collaborators, not a database, so there is nothing to roll back — the tests
// that care about atomicity assert on what was and was not written instead.
type inlineTx struct{}

func (inlineTx) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

type fakeRecords struct {
	record  *domdlq.DLQRecord
	updated bool
}

func (f *fakeRecords) Create(context.Context, *domdlq.DLQRecord) error { return nil }

func (f *fakeRecords) GetByID(_ context.Context, id string) (*domdlq.DLQRecord, error) {
	if f.record != nil && f.record.DLQID == id {
		return f.record, nil
	}
	return nil, nil
}

func (f *fakeRecords) ListPending(context.Context, string, int) ([]domdlq.DLQRecord, error) {
	return nil, nil
}

func (f *fakeRecords) Update(context.Context, *domdlq.DLQRecord) error {
	f.updated = true
	return nil
}

// fakeActions mirrors the two CHECK constraints on integration.dlq_actions, so
// the tests exercise the same rules the database enforces.
type fakeActions struct {
	recorded []domdlq.Action
}

func (f *fakeActions) Record(_ context.Context, a domdlq.Action) (string, error) {
	a.ActionID = "action-1"
	f.recorded = append(f.recorded, a)
	return a.ActionID, nil
}

func (f *fakeActions) Get(_ context.Context, actionID string) (*domdlq.Action, error) {
	for i := range f.recorded {
		if f.recorded[i].ActionID == actionID {
			return &f.recorded[i], nil
		}
	}
	return nil, nil
}

func (f *fakeActions) Approve(_ context.Context, actionID, approver string) error {
	for i := range f.recorded {
		if f.recorded[i].ActionID != actionID {
			continue
		}
		if f.recorded[i].Status != domdlq.ActionPendingApproval {
			return domdlq.ErrActionNotPending
		}
		// ck_dlq_action_maker_checker
		if strings.EqualFold(f.recorded[i].RequestedBy, approver) {
			return domdlq.ErrSelfApproval
		}
		f.recorded[i].ApprovedBy = approver
		f.recorded[i].Status = domdlq.ActionExecuted
		return nil
	}
	return domdlq.ErrActionNotPending
}

func (f *fakeActions) ListForRecord(context.Context, string) ([]domdlq.Action, error) {
	return f.recorded, nil
}

type fakeOutbox struct {
	messages []outbox.Outbox
}

func (f *fakeOutbox) Create(_ context.Context, msg *outbox.Outbox) error {
	f.messages = append(f.messages, *msg)
	return nil
}

func (f *fakeOutbox) GetPending(context.Context, int) ([]outbox.Outbox, error) { return nil, nil }
func (f *fakeOutbox) MarkProcessed(context.Context, string) error              { return nil }
