package safeconnections

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	lp "zoikonex/customer-account/internal/domain/lineprotection"
	sc "zoikonex/customer-account/internal/domain/safeconnections"
	lpUC "zoikonex/customer-account/internal/usecase/lineprotection"
)

const tenant = "11111111-1111-1111-1111-111111111111"

type memRepo struct {
	cases    map[string]*sc.Case
	disposed int
}

func (m *memRepo) Create(_ context.Context, c *sc.Case) error {
	if m.cases == nil {
		m.cases = map[string]*sc.Case{}
	}
	c.CaseID, c.Version = "case-1", 1
	cp := *c
	cp.Lines = append([]sc.Line(nil), c.Lines...)
	m.cases[c.CaseID] = &cp
	return nil
}
func (m *memRepo) Get(_ context.Context, _, id string) (*sc.Case, error) {
	if c, ok := m.cases[id]; ok {
		cp := *c
		cp.Lines = append([]sc.Line(nil), c.Lines...) // a read never shares the stored lines
		return &cp, nil
	}
	return nil, nil
}
func (m *memRepo) ListOpen(context.Context, string, int) ([]sc.Case, error)   { return nil, nil }
func (m *memRepo) ListClosed(context.Context, string, int) ([]sc.Case, error) { return nil, nil }
func (m *memRepo) Update(_ context.Context, c *sc.Case) error {
	if m.cases[c.CaseID].Version != c.Version {
		return sc.ErrVersionConflict
	}
	c.Version++
	cp := *c
	m.cases[c.CaseID] = &cp
	return nil
}
func (m *memRepo) ListAtRisk(_ context.Context, before time.Time, _ int) ([]sc.Case, error) {
	out := []sc.Case{}
	for _, c := range m.cases {
		if c.Open() && c.DueAt.Before(before) {
			out = append(out, *c)
		}
	}
	return out, nil
}
func (m *memRepo) DisposeDue(_ context.Context, now time.Time, _ int) ([]sc.Case, error) {
	out := []sc.Case{}
	for _, c := range m.cases {
		if c.DisposedAt == nil && !now.Before(c.DisposeAfter) && (c.RetainUntil == nil || !now.Before(*c.RetainUntil)) {
			c.DisposedAt, c.Checklist, c.Lines = &now, sc.Checklist{}, nil
			out = append(out, sc.Case{CaseID: c.CaseID, TenantID: c.TenantID})
		}
	}
	m.disposed += len(out)
	return out, nil
}
func (m *memRepo) SetEvidenceID(context.Context, string, string, string) error { return nil }

type fakeLines struct {
	protected map[string]string // msisdn -> protection id
	holds     []lpUC.PlaceAlertHoldInput
}

func (f *fakeLines) ProtectionFor(_ context.Context, _, msisdn string) (string, error) {
	return f.protected[msisdn], nil
}
func (f *fakeLines) PlaceAlertHold(_ context.Context, in lpUC.PlaceAlertHoldInput) (*lp.AlertHold, error) {
	f.holds = append(f.holds, in)
	if in.ProtectionID == "p-held" {
		return nil, lp.ErrHoldExists
	}
	return &lp.AlertHold{HoldID: "h"}, nil
}

type fakeTx struct{}

func (fakeTx) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

type fakeLedger struct {
	payloads []map[string]any
	err      error
}

func (f *fakeLedger) Append(_ context.Context, r *evidenceclient.AppendRequest) (*evidenceclient.AppendResponse, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.payloads = append(f.payloads, r.Payload.(map[string]any))
	return &evidenceclient.AppendResponse{EvidenceID: "ev-" + r.EventID}, nil
}
func (f *fakeLedger) Verify(context.Context, string) (*evidenceclient.VerifyResponse, error) {
	return nil, errors.New("not used")
}

func newUC(repo *memRepo, lines *fakeLines, ledger *fakeLedger, now time.Time) *Usecase {
	u := New(repo, lines, fakeTx{}, ledger)
	u.now = func() time.Time { return now }
	return u
}

var monday = time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC) // 10:00 in New York

func intake() OpenInput {
	return OpenInput{TenantID: tenant, Actor: "handler@x",
		Lines: []sc.Line{{MSISDN: "+1 646 555 0100", Role: sc.RoleSurvivor}, {MSISDN: "6465550101", Role: sc.RoleAbuser},
			{MSISDN: "6465550102", Role: sc.RoleSurvivor}},
		Checklist: sc.Checklist{ReliefRequested: true, NamesProvided: true, ContactMethod: "SMS", EvidenceType: "POLICE_REPORT"}}
}

// Intake holds the alerts on every protected line it names, and the evidence
// carries no number.
func TestUnitOpenHoldsAlertsOnEveryProtectedLine(t *testing.T) {
	repo := &memRepo{}
	lines := &fakeLines{protected: map[string]string{"6465550100": "p-1", "6465550101": "p-held"}}
	ledger := &fakeLedger{}
	c, err := newUC(repo, lines, ledger, monday).Open(context.Background(), intake())
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != sc.StatusComplete || c.CompletedAt == nil || !c.CompletedAt.Equal(monday) || !c.DueAt.Equal(sc.Deadline(monday)) {
		t.Fatalf("a complete intake: %+v", c)
	}
	if !c.DisposeAfter.Equal(monday.Add(sc.DisposalAfter)) {
		t.Fatalf("dispose after %v", c.DisposeAfter)
	}
	if len(lines.holds) != 2 || lines.holds[0].CaseRef != "case-1" {
		t.Fatalf("holds %+v (an already held line is not an error; an unprotected line gets none)", lines.holds)
	}
	if c.Lines[2].ProtectionID != "" || c.Lines[0].ProtectionID != "p-1" {
		t.Fatalf("lines %+v", c.Lines)
	}
	for k, v := range ledger.payloads[0] {
		if s, ok := v.(string); ok && (s == "6465550100" || s == "6465550101") {
			t.Fatalf("evidence field %s carries a number", k)
		}
	}
}

func TestUnitOpenRefusesWithoutEvidenceOrWithAFutureReceipt(t *testing.T) {
	if _, err := newUC(&memRepo{}, &fakeLines{}, &fakeLedger{err: errors.New("down")}, monday).Open(context.Background(), intake()); !errors.Is(err, ErrEvidenceUnavailable) {
		t.Fatalf("opened without evidence: %v", err)
	}
	in := intake()
	in.ReceivedAt = monday.Add(time.Hour)
	if _, err := newUC(&memRepo{}, &fakeLines{}, &fakeLedger{}, monday).Open(context.Background(), in); !errors.Is(err, sc.ErrInvalidReceivedAt) {
		t.Fatalf("future receipt: %v", err)
	}
}

// An incomplete request keeps the two-business-day deadline of its receipt
// (64.6402(e)); completing it starts the separation deadline (64.6402(a)).
func TestUnitCompletingACaseStartsItsDeadline(t *testing.T) {
	repo := &memRepo{}
	in := intake()
	in.Checklist.EvidenceType = ""
	u := newUC(repo, &fakeLines{}, &fakeLedger{}, monday)
	c, err := u.Open(context.Background(), in)
	if err != nil || c.Status != sc.StatusReceived || !c.DueAt.Equal(sc.Deadline(monday)) || len(c.Missing) != 1 {
		t.Fatalf("incomplete: %+v %v", c, err)
	}
	tuesday := monday.Add(24 * time.Hour)
	u.now = func() time.Time { return tuesday }
	k := in.Checklist
	k.EvidenceType = "PROTECTIVE_ORDER"
	c, err = u.Update(context.Background(), UpdateInput{TenantID: tenant, CaseID: c.CaseID, Version: 1, Checklist: &k, Actor: "handler@x"})
	if err != nil || c.Status != sc.StatusComplete || !c.DueAt.Equal(sc.Deadline(tuesday)) {
		t.Fatalf("completed: %+v %v", c, err)
	}
	if _, err := u.Update(context.Background(), UpdateInput{TenantID: tenant, CaseID: c.CaseID, Version: 1, Checklist: &k}); !errors.Is(err, sc.ErrVersionConflict) {
		t.Fatalf("stale update: %v", err)
	}
	u.now = func() time.Time { return sc.Deadline(tuesday).Add(time.Minute) }
	if got, _ := u.Get(context.Background(), tenant, c.CaseID); !got.Overdue {
		t.Fatal("an open case past its deadline is not overdue")
	}
}

func TestUnitCloseAndNotices(t *testing.T) {
	repo := &memRepo{}
	u := newUC(repo, &fakeLines{}, &fakeLedger{}, monday)
	c, _ := u.Open(context.Background(), intake())
	if _, err := u.RecordNotice(context.Background(), NoticeInput{TenantID: tenant, CaseID: c.CaseID, Version: 1, Kind: sc.NoticeOutcome}); !errors.Is(err, sc.ErrCannotClose) {
		t.Fatalf("an outcome notice before the outcome: %v", err)
	}
	c, err := u.RecordNotice(context.Background(), NoticeInput{TenantID: tenant, CaseID: c.CaseID, Version: 1, Kind: sc.NoticeSubmission})
	if err != nil || c.SubmissionNoticeAt == nil {
		t.Fatalf("submission notice: %+v %v", c, err)
	}
	if _, err := u.Close(context.Background(), CloseInput{TenantID: tenant, CaseID: c.CaseID, Version: c.Version, Outcome: sc.StatusSeparated}); !errors.Is(err, sc.ErrCannotClose) {
		t.Fatalf("separated before authentication: %v", err)
	}
	verified, method := sc.AuthVerified, "LINE_USER_CHECK"
	c, err = u.Update(context.Background(), UpdateInput{TenantID: tenant, CaseID: c.CaseID, Version: c.Version, AuthStatus: &verified, AuthMethod: &method})
	if err != nil {
		t.Fatal(err)
	}
	c, err = u.Close(context.Background(), CloseInput{TenantID: tenant, CaseID: c.CaseID, Version: c.Version, Outcome: sc.StatusSeparated})
	if err != nil || c.Status != sc.StatusSeparated || c.ClosedAt == nil || c.Overdue {
		t.Fatalf("separated: %+v %v", c, err)
	}
	if _, err := u.Update(context.Background(), UpdateInput{TenantID: tenant, CaseID: c.CaseID, Version: c.Version, AuthStatus: &verified}); !errors.Is(err, sc.ErrClosed) {
		t.Fatalf("a closed case changed: %v", err)
	}
	if c, err = u.RecordNotice(context.Background(), NoticeInput{TenantID: tenant, CaseID: c.CaseID, Version: c.Version, Kind: sc.NoticeOutcome}); err != nil || c.OutcomeNoticeAt == nil {
		t.Fatalf("outcome notice: %v", err)
	}
}

// Disposal happens even when the Evidence Ledger is down: the duty to dispose
// does not wait on the record of it.
func TestUnitDisposalDoesNotWaitOnTheLedger(t *testing.T) {
	repo := &memRepo{}
	ledger := &fakeLedger{}
	u := newUC(repo, &fakeLines{}, ledger, monday)
	c, _ := u.Open(context.Background(), intake())
	u.now = func() time.Time { return monday.Add(sc.DisposalAfter - time.Minute) }
	if n, err := u.DisposeDue(context.Background()); n != 0 || err != nil {
		t.Fatalf("disposed early: %d %v", n, err)
	}
	u.now = func() time.Time { return monday.Add(sc.DisposalAfter) }
	ledger.err = errors.New("down")
	n, err := u.DisposeDue(context.Background())
	if n != 1 || err == nil || repo.cases[c.CaseID].DisposedAt == nil || repo.cases[c.CaseID].Checklist.NamesProvided {
		t.Fatalf("disposed %d, err %v, case %+v", n, err, repo.cases[c.CaseID])
	}
	if _, err := u.Update(context.Background(), UpdateInput{TenantID: tenant, CaseID: c.CaseID, Version: repo.cases[c.CaseID].Version}); !errors.Is(err, sc.ErrClosed) {
		t.Fatalf("a disposed case changed: %v", err)
	}
}

// The changes a separation needs are recorded on the case, by count only in the
// evidence, and only for a survivor's or in-care line.
func TestUnitLineChangesArePartOfTheCase(t *testing.T) {
	repo, ledger := &memRepo{}, &fakeLedger{}
	u := newUC(repo, &fakeLines{}, ledger, monday)
	c, _ := u.Open(context.Background(), intake())
	if !c.AccountLocked {
		t.Fatal("a complete request does not lock the account")
	}
	for _, bad := range []string{"6465550101", "6465550199", "x"} { // the abuser's, not named, not a number
		if _, err := u.Update(context.Background(), UpdateInput{TenantID: tenant, CaseID: c.CaseID, Version: 1,
			LineChanges: []sc.LineChange{{MSISDN: bad, Cancellation: true}}}); !errors.Is(err, sc.ErrInvalidLineChange) {
			t.Fatalf("line change on %s: %v", bad, err)
		}
	}
	c, err := u.Update(context.Background(), UpdateInput{TenantID: tenant, CaseID: c.CaseID, Version: 1,
		LineChanges: []sc.LineChange{{MSISDN: "+1 646 555 0100", SIMChange: true, Cancellation: true}}})
	if err != nil || !c.Lines[0].SIMChangeRequested || !c.Lines[0].CancellationRequested || c.Lines[0].PortOutRequested || c.Lines[2].SIMChangeRequested {
		t.Fatalf("line changes %+v %v", c, err)
	}
	last := ledger.payloads[len(ledger.payloads)-1]
	if last["sim_changes_requested"] != 1 || last["port_outs_requested"] != 0 || last["account_locked"] != true {
		t.Fatalf("evidence %+v", last)
	}
	c, err = u.Close(context.Background(), CloseInput{TenantID: tenant, CaseID: c.CaseID, Version: c.Version, Outcome: sc.StatusWithdrawn})
	if err != nil || c.AccountLocked {
		t.Fatalf("the lock outlived the case: %+v %v", c, err)
	}
}

func TestUnitAtRiskFromOneDayBeforeTheDeadline(t *testing.T) {
	u := newUC(&memRepo{}, &fakeLines{}, &fakeLedger{}, monday)
	c, _ := u.Open(context.Background(), intake())
	for _, s := range []struct {
		at              time.Time
		listed, overdue bool
	}{
		{c.DueAt.Add(-sc.DeadlineWarning - time.Minute), false, false},
		{c.DueAt.Add(-sc.DeadlineWarning + time.Minute), true, false},
		{c.DueAt.Add(time.Minute), true, true},
	} {
		u.now = func() time.Time { return s.at }
		list, err := u.AtRisk(context.Background())
		if err != nil || (len(list) == 1) != s.listed || (s.listed && (!list[0].AtRisk || list[0].Overdue != s.overdue)) {
			t.Errorf("at %v: %+v %v", s.at, list, err)
		}
	}
}

// 47 CFR 64.6401(d)(2): a law enforcement request keeps the record past 90 days,
// always to a date, and the ordinary disposal applies again once it ends.
func TestUnitRetentionForALawEnforcementRequest(t *testing.T) {
	repo, ledger := &memRepo{}, &fakeLedger{}
	u := newUC(repo, &fakeLines{}, ledger, monday)
	c, _ := u.Open(context.Background(), intake())
	due := c.DisposeAfter
	retain := func(ref string, until time.Time) error {
		got, err := u.Retain(context.Background(), RetainInput{TenantID: tenant, CaseID: c.CaseID, Version: c.Version, RequestRef: ref, Until: until, Actor: "handler@x"})
		if err == nil {
			c = got
		}
		return err
	}
	for name, bad := range map[string]struct {
		ref   string
		until time.Time
	}{"no reference": {"", due.Add(time.Hour)}, "personal data as reference": {"Jane Doe", due.Add(time.Hour)},
		"no date": {"LE-1", time.Time{}}, "not beyond 90 days": {"LE-1", due}} {
		if err := retain(bad.ref, bad.until); !errors.Is(err, sc.ErrInvalidRetention) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := retain("LE-2026-1", due.Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	last := ledger.payloads[len(ledger.payloads)-1]
	if last["action"] != "RETAINED" || strings.Contains(fmt.Sprint(last), "LE-2026-1") {
		t.Fatalf("evidence %v", last)
	}
	disposed := func(at time.Time) int {
		u.now = func() time.Time { return at }
		n, err := u.DisposeDue(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if disposed(due.Add(time.Hour)) != 0 {
		t.Fatal("a retained record was disposed of")
	}
	end := RetainInput{TenantID: tenant, CaseID: c.CaseID, Version: c.Version, End: true, Actor: "handler@x"}
	got, err := u.Retain(context.Background(), end)
	if err != nil || got.RetainUntil != nil || got.RetentionRef != "" {
		t.Fatalf("end: %+v %v", got, err)
	}
	end.Version = got.Version
	if _, err := u.Retain(context.Background(), end); !errors.Is(err, sc.ErrNotRetained) {
		t.Fatalf("ended twice: %v", err)
	}
	if disposed(due.Add(time.Hour)) != 1 {
		t.Fatal("not disposed of once retention ended")
	}
}
