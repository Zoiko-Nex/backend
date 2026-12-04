package scheduler

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"
)

func quietDeps() Deps {
	return Deps{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func TestNewReconciliationRunner_RegisterAndIsDue(t *testing.T) {
	r := NewReconciliationRunner(1*time.Minute, quietDeps())

	// No last run → always due
	p := ProfileDef{
		ProfileID:     "prof-001",
		TenantID:      "tenant-abc",
		DomainName:    "Payments",
		PartnerName:   "StripeGateway",
		IntervalHours: 1,
	}
	r.RegisterProfile(p)

	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.isDue(&r.profiles[0], time.Now()) {
		t.Error("expected profile with no last run to be due immediately")
	}
}

func TestIsDue_NotYetDue(t *testing.T) {
	r := NewReconciliationRunner(1*time.Minute, quietDeps())
	last := time.Now().Add(-30 * time.Minute) // ran 30 min ago, interval is 1h
	p := ProfileDef{
		ProfileID:     "prof-002",
		IntervalHours: 1,
		LastRunAt:     &last,
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.isDue(&p, time.Now()) {
		t.Error("expected profile to NOT be due after 30 min with 1h interval")
	}
}

func TestIsDue_OverdueProfile(t *testing.T) {
	r := NewReconciliationRunner(1*time.Minute, quietDeps())
	last := time.Now().Add(-90 * time.Minute) // 90 min ago, interval is 1h → overdue
	p := ProfileDef{
		ProfileID:     "prof-003",
		IntervalHours: 1,
		LastRunAt:     &last,
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.isDue(&p, time.Now()) {
		t.Error("expected profile to be due after 90 min with 1h interval")
	}
}

func TestIdempotencyGuard_NoDoubleRun(t *testing.T) {
	r := NewReconciliationRunner(1*time.Millisecond, quietDeps())
	p := ProfileDef{
		ProfileID:     "prof-idempotent",
		TenantID:      "tenant-xyz",
		DomainName:    "Test",
		PartnerName:   "TestPartner",
		IntervalHours: 1,
	}
	r.RegisterProfile(p)

	// Manually mark as in-progress
	r.mu.Lock()
	r.activeRuns["prof-idempotent"] = true
	r.mu.Unlock()

	// tick should skip the in-progress profile
	r.tick(context.Background(), time.Now())

	// The run list should be empty since we blocked execution
	runs := r.ListRuns()
	if len(runs) != 0 {
		t.Errorf("expected 0 runs due to idempotency guard, got %d", len(runs))
	}
}

func TestRunnerStops_OnContextCancel(t *testing.T) {
	r := NewReconciliationRunner(100*time.Millisecond, quietDeps())
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()

	done := make(chan struct{})
	go func() {
		r.Start(ctx)
		close(done)
	}()

	select {
	case <-done:
		// OK — runner stopped when context was cancelled
	case <-time.After(1 * time.Second):
		t.Error("runner did not stop within 1s of context cancellation")
	}
}

// ─── §28 conformance ─────────────────────────────────────────────────────────

// TestNoEngineIsNotAMatch is the regression test for the fabricated result.
// executeProfile used to assign 1000/1000 matched with zero variance regardless
// of whether anything had been compared. A profile with no engine behind it must
// record that it was not reconciled and escalate it (INT-REC-001, INT-REC-003).
func TestNoEngineIsNotAMatch(t *testing.T) {
	store := &fakeRunStore{}
	incidents := &fakeIncidents{}
	deps := quietDeps()
	deps.Store, deps.Incidents = store, incidents

	r := NewReconciliationRunner(time.Minute, deps)
	r.RegisterProfile(ProfileDef{ProfileID: "prof-no-engine", TenantID: "t1", IntervalHours: 24})
	r.executeProfile(context.Background(), r.profiles[0], time.Now())

	runs := store.recorded()
	if len(runs) != 1 {
		t.Fatalf("want 1 persisted run, got %d", len(runs))
	}
	if runs[0].Status != StatusEngineUnavailable {
		t.Fatalf("want %s, got %s", StatusEngineUnavailable, runs[0].Status)
	}
	if runs[0].TotalRecords != 0 || runs[0].MatchedRecords != 0 {
		t.Fatalf("a run with no engine invented counts: total=%d matched=%d",
			runs[0].TotalRecords, runs[0].MatchedRecords)
	}
	if runs[0].ErrorMessage == "" {
		t.Error("want an error message explaining why nothing was compared")
	}

	raised := incidents.raised()
	if len(raised) != 1 {
		t.Fatalf("want 1 incident, got %d", len(raised))
	}
	if raised[0].severity != "P1" {
		t.Errorf("an unreconciled financial interface should be P1, got %s", raised[0].severity)
	}
}

func TestMatchedRunRaisesNoIncident(t *testing.T) {
	store := &fakeRunStore{}
	incidents := &fakeIncidents{}
	deps := quietDeps()
	deps.Store, deps.Incidents = store, incidents
	deps.Engine = engineFunc(func(context.Context, ProfileDef, time.Time, time.Time) (Result, error) {
		return Result{TotalRecords: 42, MatchedRecords: 42, CurrencyCode: "GBP"}, nil
	})

	r := NewReconciliationRunner(time.Minute, deps)
	r.RegisterProfile(ProfileDef{ProfileID: "prof-clean", TenantID: "t1", IntervalHours: 24})
	r.executeProfile(context.Background(), r.profiles[0], time.Now())

	if got := store.recorded()[0].Status; got != StatusMatched {
		t.Fatalf("want %s, got %s", StatusMatched, got)
	}
	if n := len(incidents.raised()); n != 0 {
		t.Fatalf("a clean match raised %d incidents", n)
	}
}

// TestVarianceWithinToleranceStillMatches covers INT-MON-001 arithmetic: the
// comparison is in integer minor units, not a float.
func TestVarianceWithinToleranceStillMatches(t *testing.T) {
	cases := []struct {
		name      string
		variance  int64
		tolerance int64
		want      ReconciliationStatus
	}{
		{"within tolerance", 50, 100, StatusMatched},
		{"negative within tolerance", -50, 100, StatusMatched},
		{"exactly at tolerance", 100, 100, StatusMatched},
		{"beyond tolerance", 101, 100, StatusDiscrepancy},
		{"negative beyond tolerance", -101, 100, StatusDiscrepancy},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeRunStore{}
			deps := quietDeps()
			deps.Store, deps.Incidents = store, &fakeIncidents{}
			deps.Engine = engineFunc(func(context.Context, ProfileDef, time.Time, time.Time) (Result, error) {
				return Result{TotalRecords: 10, MatchedRecords: 10, VarianceMinorUnits: tc.variance}, nil
			})

			r := NewReconciliationRunner(time.Minute, deps)
			r.RegisterProfile(ProfileDef{
				ProfileID:           "prof-tol",
				TenantID:            "t1",
				IntervalHours:       24,
				ToleranceMinorUnits: tc.tolerance,
				CurrencyCode:        "USD",
			})
			r.executeProfile(context.Background(), r.profiles[0], time.Now())

			if got := store.recorded()[0].Status; got != tc.want {
				t.Fatalf("variance %d against tolerance %d: want %s, got %s",
					tc.variance, tc.tolerance, tc.want, got)
			}
		})
	}
}

func TestEngineErrorIsFailedNotMatched(t *testing.T) {
	store := &fakeRunStore{}
	incidents := &fakeIncidents{}
	deps := quietDeps()
	deps.Store, deps.Incidents = store, incidents
	deps.Engine = engineFunc(func(context.Context, ProfileDef, time.Time, time.Time) (Result, error) {
		return Result{}, errors.New("provider statement unavailable")
	})

	r := NewReconciliationRunner(time.Minute, deps)
	r.RegisterProfile(ProfileDef{ProfileID: "prof-err", TenantID: "t1", IntervalHours: 24})
	r.executeProfile(context.Background(), r.profiles[0], time.Now())

	run := store.recorded()[0]
	if run.Status != StatusFailed {
		t.Fatalf("want %s, got %s", StatusFailed, run.Status)
	}
	if run.ErrorMessage != "provider statement unavailable" {
		t.Errorf("engine error not carried onto the run: %q", run.ErrorMessage)
	}
	if len(incidents.raised()) != 1 {
		t.Error("a failed run did not raise an incident")
	}
}

// TestRefreshPreservesLastRun stops a control-plane reload from re-triggering
// every profile on the next tick.
func TestRefreshPreservesLastRun(t *testing.T) {
	last := time.Now().Add(-time.Minute)
	deps := quietDeps()
	deps.Source = sourceFunc(func(context.Context) ([]ProfileDef, error) {
		return []ProfileDef{{ProfileID: "prof-a", IntervalHours: 24}}, nil
	})

	r := NewReconciliationRunner(time.Minute, deps)
	r.RegisterProfile(ProfileDef{ProfileID: "prof-a", IntervalHours: 24, LastRunAt: &last})
	r.refreshProfiles(context.Background())

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.profiles[0].LastRunAt == nil {
		t.Fatal("reload dropped LastRunAt, so the profile would run again immediately")
	}
}

// ─── fakes ───────────────────────────────────────────────────────────────────

type engineFunc func(context.Context, ProfileDef, time.Time, time.Time) (Result, error)

func (f engineFunc) RunThreeWay(ctx context.Context, p ProfileDef, s, e time.Time) (Result, error) {
	return f(ctx, p, s, e)
}

type sourceFunc func(context.Context) ([]ProfileDef, error)

func (f sourceFunc) ListActiveReconciliationProfiles(ctx context.Context) ([]ProfileDef, error) {
	return f(ctx)
}

type fakeRunStore struct {
	mu   sync.Mutex
	runs []RunRecord
}

func (s *fakeRunStore) RecordReconciliationRun(_ context.Context, rec RunRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs = append(s.runs, rec)
	return nil
}

func (s *fakeRunStore) recorded() []RunRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]RunRecord(nil), s.runs...)
}

type incident struct {
	tenantID, partner, severity, title string
}

type fakeIncidents struct {
	mu        sync.Mutex
	incidents []incident
}

func (i *fakeIncidents) RaiseIncident(_ context.Context, tenantID, partner, severity, title, _ string) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.incidents = append(i.incidents, incident{tenantID, partner, severity, title})
	return nil
}

func (i *fakeIncidents) raised() []incident {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]incident(nil), i.incidents...)
}

// TestIncompleteCoverageIsNotAMatch is the runner's half of the rule the engine
// reports.
//
// The engine says which legs it compared; the runner decides what may be
// claimed. A comparison that found nothing wrong in two of three legs has not
// answered a three-way profile's question, and recording it MATCHED is how a
// missing ledger becomes a clean bill of health.
func TestIncompleteCoverageIsNotAMatch(t *testing.T) {
	store := &fakeRunStore{}
	incidents := &fakeIncidents{}
	deps := quietDeps()
	deps.Store, deps.Incidents = store, incidents
	deps.Engine = engineFunc(func(context.Context, ProfileDef, time.Time, time.Time) (Result, error) {
		return Result{
			TotalRecords: 10, MatchedRecords: 10,
			LegsExpected: []string{"LEDGER", "PLATFORM", "PROVIDER"},
			LegsCompared: []string{"PLATFORM", "PROVIDER"},
		}, nil
	})

	r := NewReconciliationRunner(time.Minute, deps)
	r.RegisterProfile(ProfileDef{ProfileID: "prof-partial", TenantID: "t1", IntervalHours: 24})
	r.executeProfile(context.Background(), r.profiles[0], time.Now())

	run := store.recorded()[0]
	if run.Status == StatusMatched {
		t.Fatal("a two-of-three comparison was recorded MATCHED")
	}
	if run.Status != StatusIncompleteCoverage {
		t.Fatalf("want %s, got %s", StatusIncompleteCoverage, run.Status)
	}
	if run.ErrorMessage == "" {
		t.Error("incomplete coverage was recorded without saying what was missing")
	}
	// It must still escalate. An unanswered question nobody is told about becomes
	// an assumed answer.
	if len(incidents.raised()) != 1 {
		t.Fatalf("incomplete coverage raised %d incidents", len(incidents.raised()))
	}
	if incidents.raised()[0].severity != "P2" {
		t.Errorf("want P2, got %s", incidents.raised()[0].severity)
	}
}

// TestFullCoverageWithNoBreaksIsAMatch — the other side, or INCOMPLETE_COVERAGE
// would be the only outcome a clean run could ever get.
func TestFullCoverageWithNoBreaksIsAMatch(t *testing.T) {
	store := &fakeRunStore{}
	incidents := &fakeIncidents{}
	deps := quietDeps()
	deps.Store, deps.Incidents = store, incidents
	deps.Engine = engineFunc(func(context.Context, ProfileDef, time.Time, time.Time) (Result, error) {
		return Result{
			TotalRecords: 10, MatchedRecords: 10,
			LegsExpected: []string{"LEDGER", "PLATFORM", "PROVIDER"},
			LegsCompared: []string{"LEDGER", "PLATFORM", "PROVIDER"},
		}, nil
	})

	r := NewReconciliationRunner(time.Minute, deps)
	r.RegisterProfile(ProfileDef{ProfileID: "prof-full", TenantID: "t1", IntervalHours: 24})
	r.executeProfile(context.Background(), r.profiles[0], time.Now())

	if got := store.recorded()[0].Status; got != StatusMatched {
		t.Fatalf("want MATCHED, got %s", got)
	}
	if n := len(incidents.raised()); n != 0 {
		t.Errorf("a fully covered clean run raised %d incidents", n)
	}
}

// TestBreaksOutrankCoverage. A break found in two legs does not become less true
// for the third not having been read.
func TestBreaksOutrankCoverage(t *testing.T) {
	store := &fakeRunStore{}
	deps := quietDeps()
	deps.Store, deps.Incidents = store, &fakeIncidents{}
	deps.Engine = engineFunc(func(context.Context, ProfileDef, time.Time, time.Time) (Result, error) {
		return Result{
			TotalRecords: 10, MatchedRecords: 8, DiscrepancyRecords: 2,
			LegsExpected: []string{"LEDGER", "PLATFORM", "PROVIDER"},
			LegsCompared: []string{"PLATFORM", "PROVIDER"},
		}, nil
	})

	r := NewReconciliationRunner(time.Minute, deps)
	r.RegisterProfile(ProfileDef{ProfileID: "prof-breaks", TenantID: "t1", IntervalHours: 24})
	r.executeProfile(context.Background(), r.profiles[0], time.Now())

	if got := store.recorded()[0].Status; got != StatusDiscrepancy {
		t.Fatalf("want DISCREPANCY_FOUND, got %s", got)
	}
}

// TestAnEngineThatReportsNoCoverageIsNotDowngraded. An engine written before
// coverage existed should not have its clean results silently reclassified.
func TestAnEngineThatReportsNoCoverageIsNotDowngraded(t *testing.T) {
	store := &fakeRunStore{}
	deps := quietDeps()
	deps.Store, deps.Incidents = store, &fakeIncidents{}
	deps.Engine = engineFunc(func(context.Context, ProfileDef, time.Time, time.Time) (Result, error) {
		return Result{TotalRecords: 5, MatchedRecords: 5}, nil
	})

	r := NewReconciliationRunner(time.Minute, deps)
	r.RegisterProfile(ProfileDef{ProfileID: "prof-legacy", TenantID: "t1", IntervalHours: 24})
	r.executeProfile(context.Background(), r.profiles[0], time.Now())

	if got := store.recorded()[0].Status; got != StatusMatched {
		t.Fatalf("want MATCHED, got %s", got)
	}
}

// onceIncidents opens an incident only while none with the same title is open,
// as the Postgres raiser does.
type onceIncidents struct {
	fakeIncidents
	open map[string]bool
}

func (o *onceIncidents) RaiseIncidentOnce(ctx context.Context, tenantID, partner, severity, title, d string) (bool, error) {
	if o.open[tenantID+"|"+partner+"|"+title] {
		return false, nil
	}
	o.open[tenantID+"|"+partner+"|"+title] = true
	return true, o.RaiseIncident(ctx, tenantID, partner, severity, title, d)
}

// A condition that persists across runs is one incident, not one per interval.
func TestPersistentConditionRaisesOneIncident(t *testing.T) {
	incidents := &onceIncidents{open: map[string]bool{}}
	deps := quietDeps()
	deps.Store, deps.Incidents = &fakeRunStore{}, incidents
	deps.Engine = engineFunc(func(context.Context, ProfileDef, time.Time, time.Time) (Result, error) {
		return Result{}, errors.New("ledger unreachable")
	})
	r := NewReconciliationRunner(time.Minute, deps)
	r.RegisterProfile(ProfileDef{ProfileID: "p", TenantID: "t1", PartnerName: "nexus", IntervalHours: 1})

	now := time.Now()
	for i := range 4 {
		r.executeProfile(context.Background(), r.profiles[0], now.Add(time.Duration(i)*time.Hour))
	}
	if n := len(incidents.raised()); n != 1 {
		t.Fatalf("four failing runs raised %d incidents, want 1", n)
	}
}
