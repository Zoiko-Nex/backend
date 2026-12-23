package carrierbilling

import (
	"context"
	"errors"
	"testing"
	"time"

	"zoikonex/revenue-assurance/internal/domain/leakage"
	"zoikonex/revenue-assurance/internal/domain/reconciliation"
)

type fakeLines struct {
	pages [][]BilledLine
	err   error
}

func (f *fakeLines) ActiveLines(_ context.Context, cursor string) ([]BilledLine, string, error) {
	if f.err != nil {
		return nil, "", f.err
	}
	i := 0
	if cursor == "p2" {
		i = 1
	}
	next := ""
	if i+1 < len(f.pages) {
		next = "p2"
	}
	return f.pages[i], next, nil
}

type fakeCarrier map[string]*CarrierLine

func (f fakeCarrier) Lookup(_ context.Context, msisdn, _ string) (*CarrierLine, error) {
	if c, ok := f[msisdn]; ok {
		return c, nil
	}
	return nil, errors.New("UAT_SUBSCRIBER_NOT_ALLOWED")
}

type fakeRuns struct {
	status                                string
	checked, matched, mismatched, missing int64
	cases                                 int
}

func (f *fakeRuns) StartRun(_ context.Context, _, _, runType string, _, _ time.Time, _ string) (*reconciliation.ReconciliationRun, error) {
	if runType != reconciliation.RunTypeCarrierToBilling {
		return nil, errors.New("wrong run type")
	}
	return &reconciliation.ReconciliationRun{ID: "run1"}, nil
}
func (f *fakeRuns) CompleteRun(_ context.Context, _, _ string, c, m, mm, miss int64, cases int, _, _, _ string) error {
	f.status, f.checked, f.matched, f.mismatched, f.missing, f.cases = "COMPLETED", c, m, mm, miss, cases
	return nil
}
func (f *fakeRuns) FailRun(context.Context, string, string, string, string) error {
	f.status = "FAILED"
	return nil
}
func (f *fakeRuns) PartialRun(_ context.Context, _, _ string, c, m, mm, miss int64, cases int, _, _, _, _ string) error {
	f.status, f.checked, f.matched, f.mismatched, f.missing, f.cases = "PARTIAL", c, m, mm, miss, cases
	return nil
}
func (f *fakeRuns) GetRun(context.Context, string, string) (*reconciliation.ReconciliationRun, error) {
	return nil, nil
}
func (f *fakeRuns) ListRuns(context.Context, string, string, string, int, string) ([]reconciliation.ReconciliationRun, string, error) {
	return nil, "", nil
}
func (f *fakeRuns) GetDashboard(context.Context, string) (map[string]int, error) { return nil, nil }

type opened struct{ kind, source string }

type fakeCases struct{ opened []opened }

func (f *fakeCases) OpenCase(_ context.Context, _, _, _, kind, _, _ string, amount *int64, _, srcType, srcID, _ string) (*leakage.LeakageCase, error) {
	if amount != nil || srcType != "OrderActivation" {
		return nil, errors.New("a check must not invent an amount")
	}
	f.opened = append(f.opened, opened{kind, srcID})
	return &leakage.LeakageCase{ID: "case-" + srcID}, nil
}
func (f *fakeCases) InvestigateCase(context.Context, string, string, string, string) error {
	return nil
}
func (f *fakeCases) ResolveCase(context.Context, string, string, string, string) error  { return nil }
func (f *fakeCases) WriteOffCase(context.Context, string, string, string, string) error { return nil }
func (f *fakeCases) MarkFalsePositive(context.Context, string, string, string, string) error {
	return nil
}
func (f *fakeCases) GetCase(context.Context, string, string) (*leakage.LeakageCase, error) {
	return nil, nil
}
func (f *fakeCases) ListCases(context.Context, string, string, string, string, int, string) ([]leakage.LeakageCase, string, error) {
	return nil, "", nil
}
func (f *fakeCases) ListByRun(context.Context, string, string, int) ([]leakage.LeakageCase, error) {
	return nil, nil
}
func (f *fakeCases) GetDashboard(context.Context, string) (map[string]any, error) { return nil, nil }

func TestUnitEachBilledLineIsJudgedOnWhatTheCarrierSays(t *testing.T) {
	lines := &fakeLines{pages: [][]BilledLine{
		{{ActivationID: "a1", MSISDN: "1", PlanReference: "DXM0001"}, // matches
			{ActivationID: "a2", MSISDN: "2", PlanReference: "DXM0001"},  // carrier on another plan
			{ActivationID: "a3", MSISDN: "3", PlanReference: "DXM0001"}}, // suspended at carrier
		{{ActivationID: "a4", MSISDN: "4", PlanReference: "DXM0001"}, // carrier plan not mapped
			{ActivationID: "a5", MSISDN: "5", PlanReference: "DXM0001"}, // carrier state unknown
			{ActivationID: "a6", MSISDN: "6", PlanReference: "DXM0001"}, // carrier cannot be asked
			{ActivationID: "a7", PlanReference: "DXM0001"}},             // nothing to look up
	}}
	carrier := fakeCarrier{
		"1": {State: "ACTIVE", PlanReference: "DXM0001"},
		"2": {State: "ACTIVE", PlanReference: "DXM0002"},
		"3": {State: "SUSPENDED", PlanReference: "DXM0001"},
		"4": {State: "ACTIVE"},
		"5": {State: "UNKNOWN"},
	}
	runs, cases := &fakeRuns{}, &fakeCases{}
	res, err := New(lines, carrier, runs, cases).Run(context.Background(), "t1", "", "ra@x")
	if err != nil {
		t.Fatal(err)
	}
	if res.Lines != 7 || res.Checked != 4 || res.Matched != 2 || res.Mismatched != 2 || res.NotChecked != 3 {
		t.Fatalf("%+v", res)
	}
	want := []opened{{leakage.LeakageTypeCarrierPlanMismatch, "a2"}, {leakage.LeakageTypeBilledLineNotLive, "a3"}}
	if len(cases.opened) != 2 || cases.opened[0] != want[0] || cases.opened[1] != want[1] {
		t.Fatalf("cases %+v", cases.opened)
	}
	if runs.status != "PARTIAL" || runs.missing != 3 || runs.cases != 2 || res.Status != reconciliation.StatusPartial {
		t.Fatalf("a run with lines not checked must be PARTIAL: %+v", runs)
	}
}

func TestUnitAllCheckedCompletesAndUnreadableLinesFail(t *testing.T) {
	runs := &fakeRuns{}
	res, err := New(&fakeLines{pages: [][]BilledLine{{{ActivationID: "a1", MSISDN: "1", PlanReference: "P"}}}},
		fakeCarrier{"1": {State: "ACTIVE", PlanReference: "P"}}, runs, &fakeCases{}).Run(context.Background(), "t1", "b1", "x")
	if err != nil || runs.status != "COMPLETED" || res.Matched != 1 {
		t.Fatalf("%+v %v %s", res, err, runs.status)
	}
	runs = &fakeRuns{}
	if _, err := New(&fakeLines{err: errors.New("down")}, fakeCarrier{}, runs, &fakeCases{}).Run(context.Background(), "t1", "b1", "x"); err == nil || runs.status != "FAILED" {
		t.Fatalf("unreadable billed lines must fail the run: %v %s", err, runs.status)
	}
}
