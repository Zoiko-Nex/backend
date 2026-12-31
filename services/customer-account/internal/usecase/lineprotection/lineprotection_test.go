package lineprotection

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	"zoikonex/customer-account/internal/domain/account"
	dom "zoikonex/customer-account/internal/domain/lineprotection"
	"zoikonex/customer-account/internal/domain/outbox"
)

const tenant = "11111111-1111-1111-1111-111111111111"

type fakeTx struct{}

func (fakeTx) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

type fakeOutbox struct{ events []outbox.Outbox }

func (f *fakeOutbox) Create(_ context.Context, m *outbox.Outbox) error {
	f.events = append(f.events, *m)
	return nil
}
func (f *fakeOutbox) GetPending(context.Context, int) ([]outbox.Outbox, error) { return nil, nil }
func (f *fakeOutbox) MarkProcessed(context.Context, string) error              { return nil }

type fakeAccounts struct{ a *account.Account }

func (f fakeAccounts) GetByID(context.Context, string, string) (*account.Account, error) {
	return f.a, nil
}

type fakeRepo struct {
	measures    map[string]*dom.Measure
	line        *dom.Line
	failures    int
	recorded    []dom.RequestRecord
	recordErr   error
	protections map[string]*dom.Protection
	evidenceIDs map[string]string // aggregate id -> evidence id
	emails      map[string]string // msisdn -> verified email
	holds       map[string]*dom.AlertHold
	heldLines   map[string]bool // msisdn -> has an active hold
	anyLocked   bool            // some account of the tenant is locked
}

func (f *fakeRepo) AccountLocked(context.Context, string, string) (bool, error) { return false, nil }
func (f *fakeRepo) AnyAccountLocked(context.Context, string) (bool, error)      { return f.anyLocked, nil }

func (f *fakeRepo) CreateAlertHold(_ context.Context, h *dom.AlertHold) error {
	for _, x := range f.holds {
		if x.ProtectionID == h.ProtectionID && x.Status == dom.HoldActive {
			return dom.ErrHoldExists
		}
	}
	if f.holds == nil {
		f.holds = map[string]*dom.AlertHold{}
	}
	h.HoldID, h.Status, h.Version = "h"+strconv.Itoa(len(f.holds)+1), dom.HoldActive, 1
	c := *h
	f.holds[h.HoldID] = &c
	return nil
}
func (f *fakeRepo) GetAlertHold(_ context.Context, _, id string) (*dom.AlertHold, error) {
	if h, ok := f.holds[id]; ok {
		c := *h
		return &c, nil
	}
	return nil, nil
}
func (f *fakeRepo) ListAlertHolds(context.Context, string, string) ([]dom.AlertHold, error) {
	return nil, nil
}
func (f *fakeRepo) ReleaseAlertHold(_ context.Context, h *dom.AlertHold) error {
	if f.holds[h.HoldID].Version != h.Version {
		return dom.ErrVersionConflict
	}
	h.Version++
	c := *h
	f.holds[h.HoldID] = &c
	return nil
}
func (f *fakeRepo) AlertWithheld(_ context.Context, _, msisdn string) (bool, error) {
	return f.heldLines[msisdn], nil
}

func (f *fakeRepo) AlertEmailToken(_ context.Context, _, msisdn string) (string, error) {
	return f.emails[msisdn], nil
}

func (f *fakeRepo) SetEvidenceID(_ context.Context, _, _, aggregateID, evidenceID string) error {
	if f.evidenceIDs == nil {
		f.evidenceIDs = map[string]string{}
	}
	f.evidenceIDs[aggregateID] = evidenceID
	return nil
}

// fakeLedger records appends; err makes every append fail.
type fakeLedger struct {
	appended []evidenceclient.AppendRequest
	err      error
}

func (f *fakeLedger) Append(_ context.Context, r *evidenceclient.AppendRequest) (*evidenceclient.AppendResponse, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.appended = append(f.appended, *r)
	return &evidenceclient.AppendResponse{EvidenceID: "ev-" + r.EventID}, nil
}
func (f *fakeLedger) Verify(context.Context, string) (*evidenceclient.VerifyResponse, error) {
	return nil, errors.New("not used")
}

func (f *fakeRepo) ActiveLine(context.Context, string, string) (*dom.Line, error) {
	return f.line, nil
}
func (f *fakeRepo) CountFailures(context.Context, string, string, time.Time) (int, error) {
	return f.failures, nil
}
func (f *fakeRepo) RecordRequest(_ context.Context, v *dom.RequestRecord) error {
	if f.recordErr != nil {
		return f.recordErr
	}
	v.RequestID = "v1"
	f.recorded = append(f.recorded, *v)
	return nil
}
func (f *fakeRepo) ListOpenRequests(context.Context, string, int) ([]dom.RequestRecord, error) {
	return nil, nil
}
func (f *fakeRepo) GetRequest(_ context.Context, _, id string) (*dom.RequestRecord, error) {
	for i := range f.recorded {
		if f.recorded[i].RequestID == id {
			v := f.recorded[i]
			return &v, nil
		}
	}
	return nil, nil
}
func (f *fakeRepo) RecordConfirmation(_ context.Context, v *dom.RequestRecord) error {
	for i := range f.recorded {
		if f.recorded[i].RequestID == v.RequestID {
			f.recorded[i].ConfirmedAt, f.recorded[i].ConfirmCode, f.recorded[i].ConfirmReason = v.ConfirmedAt, v.ConfirmCode, v.ConfirmReason
			return nil
		}
	}
	return dom.ErrNotConfirmable
}
func (f *fakeRepo) ResolveRequest(_ context.Context, v *dom.RequestRecord) error {
	for i := range f.recorded {
		if f.recorded[i].RequestID == v.RequestID {
			if f.recorded[i].ReviewStatus != dom.ReviewOpen {
				return dom.ErrNotOpen
			}
			f.recorded[i].ReviewStatus = dom.ReviewResolved
		}
	}
	return nil
}
func (f *fakeRepo) CreateProtection(_ context.Context, p *dom.Protection) error {
	p.ProtectionID, p.Version, p.Status = "p1", 1, "ACTIVE"
	f.protections = map[string]*dom.Protection{"p1": p}
	return nil
}
func (f *fakeRepo) GetProtection(_ context.Context, _, id string) (*dom.Protection, error) {
	if p, ok := f.protections[id]; ok {
		c := *p
		return &c, nil
	}
	return nil, nil
}
func (f *fakeRepo) ListProtectionsByAccount(context.Context, string, string) ([]dom.Protection, error) {
	return nil, nil
}
func (f *fakeRepo) MoveNumber(context.Context, string, string, string, string, string) (*dom.Protection, error) {
	return nil, nil
}
func (f *fakeRepo) UpdateProtection(_ context.Context, p *dom.Protection) error {
	p.Version++
	c := *p
	f.protections[p.ProtectionID] = &c
	return nil
}

func (f *fakeRepo) SummariseRequests(context.Context, string, string, time.Time, time.Time) (*dom.RequestSummary, error) {
	return &dom.RequestSummary{}, nil
}
func (f *fakeRepo) CreateMeasure(_ context.Context, m *dom.Measure) error {
	m.MeasureID, m.Version, m.Status = "m1", 1, "ACTIVE"
	f.measures = map[string]*dom.Measure{"m1": m}
	return nil
}
func (f *fakeRepo) GetMeasure(_ context.Context, _, id string) (*dom.Measure, error) {
	if m, ok := f.measures[id]; ok {
		c := *m
		return &c, nil
	}
	return nil, nil
}
func (f *fakeRepo) ListMeasures(context.Context, string, time.Time, time.Time) ([]dom.Measure, error) {
	return nil, nil
}
func (f *fakeRepo) RetireMeasure(_ context.Context, m *dom.Measure) error {
	m.Version++
	c := *m
	f.measures[m.MeasureID] = &c
	return nil
}

func newUC(repo *fakeRepo, ob *fakeOutbox) *usecase {
	return newUCWithLedger(repo, ob, &fakeLedger{})
}

func newUCWithLedger(repo *fakeRepo, ob *fakeOutbox, ledger evidenceclient.Client) *usecase {
	u := New(repo, fakeAccounts{a: &account.Account{AccountID: "a1", BrandID: "b1"}}, ob, fakeTx{}, ledger, nil).(*usecase)
	u.hash = func(pin string) (string, error) { return "hash:" + pin, nil }
	u.match = func(h, pin string) bool { return h == "hash:"+pin }
	return u
}

func TestUnitValidateUnknownNumberIsHeldRecordedAndAlerted(t *testing.T) {
	repo, ob := &fakeRepo{}, &fakeOutbox{}
	d, err := newUC(repo, ob).ValidatePortOut(context.Background(),
		dom.PortOutRequest{TenantID: tenant, MSISDN: "+1 646 555 0100", AccountNumber: "X", PIN: "9999"})
	if err != nil || d.Code != dom.CodeHold || d.Review != dom.ReviewOpen {
		t.Fatalf("got %+v, %v", d, err)
	}
	if len(repo.recorded) != 1 || repo.recorded[0].MSISDN != "6465550100" || repo.recorded[0].ReviewStatus != dom.ReviewOpen {
		t.Fatalf("recorded %+v", repo.recorded)
	}
	if len(ob.events) != 1 || ob.events[0].EventType != "customer.protection_request.held.v1" {
		t.Fatalf("events %+v", ob.events)
	}
}

func TestUnitValidateNeverLeaksSecretsIntoEvents(t *testing.T) {
	repo := &fakeRepo{line: &dom.Line{Protection: dom.Protection{ProtectionID: "p1", PINHash: "hash:482913"},
		AccountNumber: "ZM-100045", AccountStatus: "ACTIVE"}}
	ob := &fakeOutbox{}
	d, err := newUC(repo, ob).ValidatePortOut(context.Background(),
		dom.PortOutRequest{TenantID: tenant, MSISDN: "6465550100", AccountNumber: "ZM-100045", PIN: "482913"})
	if err != nil || d.Code != dom.CodeApproved {
		t.Fatalf("got %+v, %v", d, err)
	}
	payload := ob.events[0].PayloadJSON
	for _, secret := range []string{"482913", "ZM-100045", "6465550100"} {
		if strings.Contains(payload, secret) {
			t.Fatalf("event payload carries %q: %s", secret, payload)
		}
	}
	if ob.events[0].EventType != "customer.protection_request.answered.v1" {
		t.Fatal(ob.events[0].EventType)
	}
}

func TestUnitValidateUsesRecentFailures(t *testing.T) {
	repo := &fakeRepo{failures: dom.MaxFailedAttempts, line: &dom.Line{
		Protection: dom.Protection{PINHash: "hash:482913"}, AccountNumber: "A", AccountStatus: "ACTIVE"}}
	d, _ := newUC(repo, &fakeOutbox{}).ValidatePortOut(context.Background(),
		dom.PortOutRequest{TenantID: tenant, MSISDN: "6465550100", AccountNumber: "A", PIN: "482913"})
	if d.Code != dom.CodeHold || d.Reason != dom.ReasonTooManyFailures {
		t.Fatalf("got %+v", d)
	}
}

func TestUnitValidateFailsWhenItCannotRecord(t *testing.T) {
	repo := &fakeRepo{recordErr: errors.New("db down"), line: &dom.Line{
		Protection: dom.Protection{PINHash: "hash:482913"}, AccountNumber: "A", AccountStatus: "ACTIVE"}}
	if _, err := newUC(repo, &fakeOutbox{}).ValidatePortOut(context.Background(),
		dom.PortOutRequest{TenantID: tenant, MSISDN: "6465550100", AccountNumber: "A", PIN: "482913"}); err == nil {
		t.Fatal("an unrecorded answer must not be returned")
	}
}

func TestUnitValidateRejectsARequestWithNoNumber(t *testing.T) {
	if _, err := newUC(&fakeRepo{}, &fakeOutbox{}).ValidatePortOut(context.Background(),
		dom.PortOutRequest{TenantID: tenant, MSISDN: "n/a"}); !errors.Is(err, dom.ErrInvalidMSISDN) {
		t.Fatal(err)
	}
}

func TestUnitProtectionStoresOnlyAPINHashAndNeedsALockReason(t *testing.T) {
	repo, ob := &fakeRepo{}, &fakeOutbox{}
	u := newUC(repo, ob)
	if _, err := u.CreateProtection(context.Background(), CreateProtectionInput{
		TenantID: tenant, AccountID: "a1", MSISDN: "6465550100", SIMChange: &LockChange{Locked: true}}); !errors.Is(err, dom.ErrInvalidReason) {
		t.Fatalf("lock without reason: %v", err)
	}
	p, err := u.CreateProtection(context.Background(), CreateProtectionInput{
		TenantID: tenant, AccountID: "a1", MSISDN: "6465550100", PIN: "482913", Actor: "agent@x"})
	if err != nil {
		t.Fatal(err)
	}
	if p.PINHash != "hash:482913" || p.BrandID != "b1" || p.PINSetAt == nil || p.PortOutLocked || p.SIMChangeLocked {
		t.Fatalf("%+v", p)
	}
	if strings.Contains(ob.events[0].PayloadJSON, "482913") {
		t.Fatal("PIN in event")
	}

	on := &LockChange{Locked: true, Reason: "customer asked"}
	if _, err := u.ChangeProtection(context.Background(), ChangeProtectionInput{
		TenantID: tenant, ProtectionID: "p1", Version: 7, SIMChange: on}); !errors.Is(err, dom.ErrVersionConflict) {
		t.Fatalf("stale version: %v", err)
	}
	p, err = u.ChangeProtection(context.Background(), ChangeProtectionInput{
		TenantID: tenant, ProtectionID: "p1", Version: 1, SIMChange: on, Actor: "agent@x"})
	if err != nil || !p.SIMChangeLocked || p.PortOutLocked || p.Version != 2 || p.SIMLockChangedBy != "agent@x" {
		t.Fatalf("%+v, %v", p, err)
	}
	last := ob.events[len(ob.events)-1]
	if last.EventType != "customer.line_protection.changed.v1" || !strings.Contains(last.PayloadJSON, `"sim_lock_changed":true`) ||
		!strings.Contains(last.PayloadJSON, `"port_lock_changed":false`) {
		t.Fatal(last)
	}
	// Asking for the state it already has is no change and no event.
	n := len(ob.events)
	if _, err := u.ChangeProtection(context.Background(), ChangeProtectionInput{
		TenantID: tenant, ProtectionID: "p1", Version: 2, SIMChange: on}); err != nil || len(ob.events) != n {
		t.Fatalf("no-op change: %v, events %d", err, len(ob.events)-n)
	}
}

func TestUnitSIMChangeCheck(t *testing.T) {
	locked := &dom.Line{Protection: dom.Protection{ProtectionID: "p1", SIMChangeLocked: true}, AccountStatus: "ACTIVE"}
	open := &dom.Line{Protection: dom.Protection{ProtectionID: "p1"}, AccountStatus: "ACTIVE"}
	for name, c := range map[string]struct {
		line   *dom.Line
		code   string
		review string
	}{
		"locked":   {locked, dom.AnswerDenied, dom.ReviewNone},
		"unlocked": {open, dom.AnswerAllowed, dom.ReviewNone},
		"not held": {nil, dom.AnswerDenied, dom.ReviewOpen},
	} {
		t.Run(name, func(t *testing.T) {
			repo, ob := &fakeRepo{line: c.line}, &fakeOutbox{}
			d, err := newUC(repo, ob).CheckSIMChange(context.Background(), LineCheck{TenantID: tenant, MSISDN: "6465550100"})
			if err != nil || d.Code != c.code || d.Review != c.review {
				t.Fatalf("got %+v, %v", d, err)
			}
			if len(repo.recorded) != 1 || repo.recorded[0].RequestType != dom.TypeSIMChange {
				t.Fatalf("recorded %+v", repo.recorded)
			}
		})
	}
	repo := &fakeRepo{line: open, recordErr: errors.New("db down")}
	if _, err := newUC(repo, &fakeOutbox{}).CheckSIMChange(context.Background(), LineCheck{TenantID: tenant, MSISDN: "6465550100"}); err == nil {
		t.Fatal("an unrecorded check must not allow a change")
	}
}

func TestUnitResolveNeedsANoteAndAnOpenRequest(t *testing.T) {
	repo, ob := &fakeRepo{}, &fakeOutbox{}
	u := newUC(repo, ob)
	_, _ = u.ValidatePortOut(context.Background(), dom.PortOutRequest{TenantID: tenant, MSISDN: "6465550100"})
	if _, err := u.ResolveRequest(context.Background(), tenant, "v1", " ", "agent"); !errors.Is(err, dom.ErrNoteRequired) {
		t.Fatal(err)
	}
	v, err := u.ResolveRequest(context.Background(), tenant, "v1", "line adopted, PIN set with customer", "agent")
	if err != nil || v.ReviewStatus != dom.ReviewResolved {
		t.Fatalf("%+v, %v", v, err)
	}
	if _, err := u.ResolveRequest(context.Background(), tenant, "v1", "again", "agent"); !errors.Is(err, dom.ErrNotOpen) {
		t.Fatal(err)
	}
}

func TestUnitMeasuresAreRecordedAndRetiredNeverRewritten(t *testing.T) {
	repo, ob := &fakeRepo{}, &fakeOutbox{}
	u := newUC(repo, ob)
	deployed := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)
	if err := u.RecordMeasure(context.Background(), &dom.Measure{TenantID: tenant, Name: "SIM-change lock",
		AppliesTo: "SIM_CHANGE", DeployedAt: deployed}); !errors.Is(err, dom.ErrInvalidMeasure) {
		t.Fatalf("no description: %v", err)
	}
	m := &dom.Measure{TenantID: tenant, Name: "SIM-change lock", Description: "Customer can lock SIM changes.",
		AppliesTo: "SIM_CHANGE", DeployedAt: deployed, CreatedBy: "compliance@x"}
	if err := u.RecordMeasure(context.Background(), m); err != nil || ob.events[0].EventType != "customer.protection_measure.deployed.v1" {
		t.Fatalf("%v %+v", err, ob.events)
	}
	if _, err := u.RetireMeasure(context.Background(), RetireMeasureInput{TenantID: tenant, MeasureID: "m1", Version: 1,
		RetiredAt: deployed.Add(-time.Hour), Reason: "replaced"}); !errors.Is(err, dom.ErrRetiredBefore) {
		t.Fatalf("retired before deployed: %v", err)
	}
	if _, err := u.RetireMeasure(context.Background(), RetireMeasureInput{TenantID: tenant, MeasureID: "m1", Version: 1,
		RetiredAt: deployed.Add(time.Hour)}); !errors.Is(err, dom.ErrInvalidReason) {
		t.Fatalf("no reason: %v", err)
	}
	got, err := u.RetireMeasure(context.Background(), RetireMeasureInput{TenantID: tenant, MeasureID: "m1", Version: 1,
		RetiredAt: deployed.Add(time.Hour), Reason: "replaced by passkeys", Actor: "compliance@x"})
	if err != nil || got.RetiredAt == nil || got.Status != "RETIRED" || got.Version != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := u.RetireMeasure(context.Background(), RetireMeasureInput{TenantID: tenant, MeasureID: "m1", Version: 2,
		RetiredAt: deployed.Add(2 * time.Hour), Reason: "again"}); !errors.Is(err, dom.ErrAlreadyRetired) {
		t.Fatalf("retire twice: %v", err)
	}
}

func TestUnitSummaryNeedsATypeAndAPeriod(t *testing.T) {
	u := newUC(&fakeRepo{}, &fakeOutbox{})
	now := time.Now()
	if _, err := u.SummariseRequests(context.Background(), tenant, "OTHER", now, now.Add(time.Hour)); !errors.Is(err, dom.ErrInvalidType) {
		t.Fatal(err)
	}
	if _, err := u.SummariseRequests(context.Background(), tenant, dom.TypeSIMChange, now, now); !errors.Is(err, dom.ErrInvalidPeriod) {
		t.Fatal(err)
	}
}

// D08 A6: every recorded answer and lock change is in the Evidence Ledger,
// its id is stored on the row and carried on the event.
func TestUnitEveryChangeIsRecordedInTheEvidenceLedger(t *testing.T) {
	repo, ob, ledger := &fakeRepo{}, &fakeOutbox{}, &fakeLedger{}
	if _, err := newUCWithLedger(repo, ob, ledger).CheckSIMChange(context.Background(),
		LineCheck{TenantID: tenant, MSISDN: "6465550100"}); err != nil {
		t.Fatal(err)
	}
	if len(ledger.appended) != 1 || len(ob.events) != 1 {
		t.Fatalf("appended %d, events %d", len(ledger.appended), len(ob.events))
	}
	a := ledger.appended[0]
	if a.ProducerService != ProducerService || a.AggregateType != "ProtectionRequest" || a.TenantID != tenant || a.EventID == "" {
		t.Errorf("append = %+v", a)
	}
	want := "ev-" + a.EventID
	if repo.evidenceIDs[a.AggregateID] != want || !strings.Contains(ob.events[0].PayloadJSON, want) {
		t.Errorf("evidence id not stored or not on the event: %v %s", repo.evidenceIDs, ob.events[0].PayloadJSON)
	}
}

// Without the ledger, or when it refuses, nothing is published and the
// caller gets ErrEvidenceUnavailable: a port-out is then held, a SIM change
// refused.
func TestUnitNoEvidenceNoChange(t *testing.T) {
	for name, ledger := range map[string]evidenceclient.Client{
		"not configured": nil,
		"ledger refuses": &fakeLedger{err: errors.New("unavailable")},
	} {
		ob := &fakeOutbox{}
		_, err := newUCWithLedger(&fakeRepo{}, ob, ledger).ValidatePortOut(context.Background(),
			dom.PortOutRequest{TenantID: tenant, MSISDN: "6465550100", AccountNumber: "A", PIN: "482913"})
		if !errors.Is(err, ErrEvidenceUnavailable) {
			t.Errorf("%s: expected ErrEvidenceUnavailable, got %v", name, err)
		}
		if len(ob.events) != 0 {
			t.Errorf("%s: an event was published without evidence", name)
		}
	}
}

// D08 A4 simulation: the line changes between the SIM-change check and the
// carrier call. The recheck right before the call decides; every recheck is
// recorded on the request and in the Evidence Ledger.
func TestUnitSIMChangeRecheckAtSend(t *testing.T) {
	open := func(id string) *dom.Line {
		return &dom.Line{Protection: dom.Protection{ProtectionID: id}, AccountStatus: "ACTIVE"}
	}
	locked := &dom.Line{Protection: dom.Protection{ProtectionID: "p1", SIMChangeLocked: true}, AccountStatus: "ACTIVE"}
	closed := &dom.Line{Protection: dom.Protection{ProtectionID: "p1"}, AccountStatus: "CLOSED"}
	cases := []struct {
		name         string
		atSend       *dom.Line
		code, reason string
	}{
		{"unchanged", open("p1"), dom.AnswerAllowed, dom.ReasonApproved},
		{"lock turned on before the send", locked, dom.AnswerDenied, dom.ReasonSIMLocked},
		{"lock on and off again before the send", open("p1"), dom.AnswerAllowed, dom.ReasonApproved},
		{"account closed before the send", closed, dom.AnswerDenied, dom.ReasonAccountClosed},
		{"line no longer protected", nil, dom.AnswerDenied, dom.ReasonNotRegistered},
		{"line registered again", open("p2"), dom.AnswerDenied, dom.ReasonProtectionChanged},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo, ob, ledger := &fakeRepo{line: open("p1")}, &fakeOutbox{}, &fakeLedger{}
			uc := newUCWithLedger(repo, ob, ledger)
			check, err := uc.CheckSIMChange(context.Background(), LineCheck{TenantID: tenant, MSISDN: "6465550100"})
			if err != nil || check.Code != dom.AnswerAllowed || check.RequestID == "" {
				t.Fatalf("check: %+v, %v", check, err)
			}
			repo.recorded[0].ProtectionID = "p1"
			repo.line = c.atSend
			d, err := uc.ConfirmSIMChange(context.Background(), tenant, check.RequestID)
			if err != nil || d.Code != c.code || d.Reason != c.reason {
				t.Fatalf("confirm: %+v, %v", d, err)
			}
			if got := repo.recorded[0]; got.ConfirmCode != c.code || got.ConfirmedAt == nil || got.AnsweredCode != dom.AnswerAllowed {
				t.Errorf("recheck not recorded beside the first answer: %+v", got)
			}
			if len(ledger.appended) != 2 || len(ob.events) != 2 || ob.events[1].EventType != "customer.protection_request.confirmed.v1" {
				t.Errorf("appended %d, events %d", len(ledger.appended), len(ob.events))
			}
		})
	}
}

// Only an allowed SIM-change check can be confirmed: a refused one stays
// refused, and a port-out answer is not a SIM change.
func TestUnitOnlyAnAllowedSIMChangeIsConfirmable(t *testing.T) {
	locked := &dom.Line{Protection: dom.Protection{ProtectionID: "p1", SIMChangeLocked: true}, AccountStatus: "ACTIVE"}
	repo := &fakeRepo{line: locked}
	uc := newUC(repo, &fakeOutbox{})
	check, err := uc.CheckSIMChange(context.Background(), LineCheck{TenantID: tenant, MSISDN: "6465550100"})
	if err != nil || check.Code != dom.AnswerDenied {
		t.Fatalf("check: %+v, %v", check, err)
	}
	repo.line = &dom.Line{Protection: dom.Protection{ProtectionID: "p1"}, AccountStatus: "ACTIVE"}
	if _, err := uc.ConfirmSIMChange(context.Background(), tenant, check.RequestID); !errors.Is(err, dom.ErrNotConfirmable) {
		t.Errorf("a refused check was confirmable: %v", err)
	}
	if _, err := uc.ConfirmSIMChange(context.Background(), tenant, "missing"); !errors.Is(err, dom.ErrNotFound) {
		t.Errorf("unknown request: %v", err)
	}
}

func TestUnitAlertEmailIsTheVerifiedEmailOfTheLine(t *testing.T) {
	repo := &fakeRepo{emails: map[string]string{"6465550100": "tok-1"}}
	uc := New(repo, nil, nil, nil, nil, fakeDetails{"tok-1": "owner@example.com"})
	if got, err := uc.AlertEmail(context.Background(), "tn", "+1 646 555 0100"); err != nil || got != "owner@example.com" {
		t.Fatalf("AlertEmail = %q, %v", got, err)
	}
	if _, err := uc.AlertEmail(context.Background(), "tn", "6465550199"); !errors.Is(err, dom.ErrNoAlertContact) {
		t.Fatalf("no email: err = %v, want ErrNoAlertContact", err)
	}
	if _, err := uc.AlertEmail(context.Background(), "tn", "12"); !errors.Is(err, dom.ErrInvalidMSISDN) {
		t.Fatalf("bad number: err = %v, want ErrInvalidMSISDN", err)
	}
}

// Safe Connections: a hold is evidenced but never published, one per line, and
// released only with a note.
func TestUnitAlertHoldIsEvidencedNotPublished(t *testing.T) {
	repo := &fakeRepo{protections: map[string]*dom.Protection{"p1": {ProtectionID: "p1", TenantID: tenant, BrandID: "b1"}}}
	ob, ledger := &fakeOutbox{}, &fakeLedger{}
	u := newUCWithLedger(repo, ob, ledger)
	ctx := context.Background()
	if _, err := u.PlaceAlertHold(ctx, PlaceAlertHoldInput{TenantID: tenant, ProtectionID: "p1", CaseRef: "Jane Doe"}); !errors.Is(err, dom.ErrInvalidCaseRef) {
		t.Fatalf("a name was accepted as case_ref: %v", err)
	}
	if _, err := u.PlaceAlertHold(ctx, PlaceAlertHoldInput{TenantID: tenant, ProtectionID: "nope"}); !errors.Is(err, dom.ErrNotFound) {
		t.Fatalf("unknown line: %v", err)
	}
	h, err := u.PlaceAlertHold(ctx, PlaceAlertHoldInput{TenantID: tenant, ProtectionID: "p1", CaseRef: "SC-2026-0001", Actor: "handler@x"})
	if err != nil || h.Status != dom.HoldActive || h.BrandID != "b1" || h.ReasonCode != dom.HoldReasonSafeConnections {
		t.Fatalf("place: %+v %v", h, err)
	}
	if _, err := u.PlaceAlertHold(ctx, PlaceAlertHoldInput{TenantID: tenant, ProtectionID: "p1"}); !errors.Is(err, dom.ErrHoldExists) {
		t.Fatalf("second hold: %v", err)
	}
	if _, err := u.ReleaseAlertHold(ctx, ReleaseAlertHoldInput{TenantID: tenant, HoldID: h.HoldID, Version: 1}); !errors.Is(err, dom.ErrNoteRequired) {
		t.Fatalf("release without a note: %v", err)
	}
	if _, err := u.ReleaseAlertHold(ctx, ReleaseAlertHoldInput{TenantID: tenant, HoldID: h.HoldID, Version: 7, Note: "done"}); !errors.Is(err, dom.ErrVersionConflict) {
		t.Fatalf("stale release: %v", err)
	}
	r, err := u.ReleaseAlertHold(ctx, ReleaseAlertHoldInput{TenantID: tenant, HoldID: h.HoldID, Version: 1, Note: "separation complete", Actor: "handler@x"})
	if err != nil || r.Status != dom.HoldReleased || r.ReleasedAt == nil || r.Version != 2 {
		t.Fatalf("release: %+v %v", r, err)
	}
	if _, err := u.ReleaseAlertHold(ctx, ReleaseAlertHoldInput{TenantID: tenant, HoldID: h.HoldID, Version: 2, Note: "again"}); !errors.Is(err, dom.ErrHoldReleased) {
		t.Fatalf("released twice: %v", err)
	}
	if len(ob.events) != 0 {
		t.Fatalf("a hold was published as an event: %+v", ob.events)
	}
	if len(ledger.appended) != 2 || repo.evidenceIDs[h.HoldID] == "" {
		t.Fatalf("evidence %d, stamped %q", len(ledger.appended), repo.evidenceIDs[h.HoldID])
	}
	for _, a := range ledger.appended {
		payload, _ := a.Payload.(map[string]any)
		if _, ok := payload["release_note"]; ok || payload["hold_id"] != h.HoldID || a.AggregateType != "LineAlertHold" {
			t.Fatalf("evidence carries the note or the wrong type: %+v", a)
		}
	}
}

func TestUnitAlertHoldNeedsTheLedger(t *testing.T) {
	repo := &fakeRepo{protections: map[string]*dom.Protection{"p1": {ProtectionID: "p1", TenantID: tenant}}}
	u := newUCWithLedger(repo, &fakeOutbox{}, &fakeLedger{err: errors.New("down")})
	if _, err := u.PlaceAlertHold(context.Background(), PlaceAlertHoldInput{TenantID: tenant, ProtectionID: "p1"}); !errors.Is(err, ErrEvidenceUnavailable) {
		t.Fatalf("placed without evidence: %v", err)
	}
}

func TestUnitAlertWithheldNormalisesTheNumber(t *testing.T) {
	u := newUC(&fakeRepo{heldLines: map[string]bool{"6465550100": true}}, &fakeOutbox{})
	if held, err := u.AlertWithheld(context.Background(), tenant, "+1 (646) 555-0100"); err != nil || !held {
		t.Fatalf("held %v %v", held, err)
	}
	if _, err := u.AlertWithheld(context.Background(), tenant, "abc"); !errors.Is(err, dom.ErrInvalidMSISDN) {
		t.Fatalf("no number: %v", err)
	}
}

// A cancellation is checked, recorded and rechecked like a SIM change, and the
// recheck sees an account locked since the check.
func TestUnitCancellationCheckAndRecheck(t *testing.T) {
	reg := func(id string, locked bool) *dom.Line {
		return &dom.Line{Protection: dom.Protection{ProtectionID: id}, AccountStatus: "ACTIVE", Separation: dom.Separation{AccountLocked: locked}}
	}
	cases := []struct {
		name            string
		before, atSend  *dom.Line
		lockedMeanwhile bool
		code, reason    string
	}{
		{"unchanged", reg("p1", false), reg("p1", false), false, dom.AnswerAllowed, dom.ReasonApproved},
		{"account locked before the send", reg("p1", false), reg("p1", true), true, dom.AnswerDenied, dom.ReasonAccountLocked},
		{"unregistered, unchanged", nil, nil, false, dom.AnswerAllowed, dom.ReasonApproved},
		{"unregistered, an account locked before the send", nil, nil, true, dom.AnswerDenied, dom.ReasonNotRegistered},
		{"registered since the check", nil, reg("p1", false), false, dom.AnswerDenied, dom.ReasonProtectionChanged},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo, ob, ledger := &fakeRepo{line: c.before}, &fakeOutbox{}, &fakeLedger{}
			uc := newUCWithLedger(repo, ob, ledger)
			check, err := uc.CheckCancellation(context.Background(), LineCheck{TenantID: tenant, MSISDN: "6465550100"})
			if err != nil || check.Code != dom.AnswerAllowed || check.RequestID == "" {
				t.Fatalf("check: %+v, %v", check, err)
			}
			if repo.recorded[0].RequestType != dom.TypeCancellation {
				t.Fatalf("recorded as %s", repo.recorded[0].RequestType)
			}
			if _, err := uc.ConfirmSIMChange(context.Background(), tenant, check.RequestID); !errors.Is(err, dom.ErrNotConfirmable) {
				t.Fatalf("a cancellation check allowed a SIM change: %v", err)
			}
			repo.line, repo.anyLocked = c.atSend, c.lockedMeanwhile
			d, err := uc.ConfirmCancellation(context.Background(), tenant, check.RequestID)
			if err != nil || d.Code != c.code || d.Reason != c.reason {
				t.Fatalf("confirm: %+v, %v", d, err)
			}
			if len(ledger.appended) != 2 || len(ob.events) != 2 {
				t.Errorf("appended %d, events %d", len(ledger.appended), len(ob.events))
			}
		})
	}
}

type fakeDetails map[string]string

func (f fakeDetails) Read(_ context.Context, _, token, purpose string) (map[string]string, error) {
	if purpose != "security_alert" {
		return nil, errors.New("wrong purpose " + purpose)
	}
	return map[string]string{"email": f[token]}, nil
}
