package reconciliation

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/scheduler"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func profile() scheduler.ProfileDef {
	return scheduler.ProfileDef{
		ProfileID: "prof-1", TenantID: "tenant-a",
		IntervalHours: 24, CurrencyCode: "USD",
	}
}

// fakeLeg is a leg source with controllable availability and data.
type fakeLeg struct {
	leg       Leg
	available bool
	data      LegData
	err       error
	fetched   bool
}

func (f *fakeLeg) Leg() Leg                       { return f.leg }
func (f *fakeLeg) Available(context.Context) bool { return f.available }
func (f *fakeLeg) Fetch(context.Context, scheduler.ProfileDef, time.Time, time.Time) (LegData, error) {
	f.fetched = true
	return f.data, f.err
}

type fakeExceptions struct{ recorded []Exception }

func (f *fakeExceptions) RecordException(_ context.Context, _, _, _ string, e Exception) error {
	f.recorded = append(f.recorded, e)
	return nil
}

func amount(v int64) *int64 { return &v }

func run(t *testing.T, exceptions ExceptionStore, sources ...LegSource) scheduler.Result {
	t.Helper()
	now := time.Now()
	result, err := New(exceptions, quiet(), sources...).
		RunThreeWay(context.Background(), profile(), now.Add(-24*time.Hour), now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	return result
}

// ─── the property this engine exists to hold ─────────────────────────────────

// TestTwoLegsIsNotAThreeWayMatch.
//
// The ledger belongs to finance-fabric-ledger, so this service compares two of
// the three legs INT-REC-001 asks for. What it finds is true; it does not answer
// the question a three-way profile asked. Reporting full coverage would make a
// missing ledger read as a clean bill of health — the same failure as the
// fabricated 1000/1000 match, one level subtler.
func TestTwoLegsIsNotAThreeWayMatch(t *testing.T) {
	result := run(t, &fakeExceptions{},
		&fakeLeg{leg: LegPlatform, available: true, data: LegData{RecordCount: 10, Records: map[string]Record{}}},
		&fakeLeg{leg: LegProvider, available: true, data: LegData{RecordCount: 10, Records: map[string]Record{}}},
	)

	if len(result.LegsExpected) != 3 {
		t.Fatalf("want 3 expected legs, got %v", result.LegsExpected)
	}
	if len(result.LegsCompared) != 2 {
		t.Fatalf("want 2 compared legs, got %v", result.LegsCompared)
	}
	if result.FullyCovered() {
		t.Fatal("a two-leg comparison reported full coverage")
	}
	if result.DiscrepancyRecords != 0 {
		t.Errorf("clean data produced %d breaks", result.DiscrepancyRecords)
	}
}

// TestFullCoverageIsPossibleOnceTheLedgerArrives — the report must actually move
// when the third source is added, or the coverage field is decoration.
func TestFullCoverageIsPossibleOnceTheLedgerArrives(t *testing.T) {
	result := run(t, &fakeExceptions{},
		&fakeLeg{leg: LegPlatform, available: true, data: LegData{Records: map[string]Record{}}},
		&fakeLeg{leg: LegProvider, available: true, data: LegData{Records: map[string]Record{}}},
		&fakeLeg{leg: LegLedger, available: true, data: LegData{Records: map[string]Record{}}},
	)
	if !result.FullyCovered() {
		t.Fatalf("three available legs did not report full coverage: %v", result.LegsCompared)
	}
}

// TestUnavailableLegIsNotFetched. "Not reachable in this deployment" is a
// different fact from "failed", and only the second is a fault.
func TestUnavailableLegIsNotFetched(t *testing.T) {
	ledger := &fakeLeg{leg: LegLedger, available: false}
	run(t, &fakeExceptions{},
		&fakeLeg{leg: LegPlatform, available: true, data: LegData{Records: map[string]Record{}}},
		ledger,
	)
	if ledger.fetched {
		t.Fatal("an unavailable leg was fetched")
	}
}

// TestAFailingLegFailsTheRun. A leg that should have been readable and was not is
// an error, not a coverage decision — otherwise a transient database fault would
// silently downgrade a three-way run to a two-way one.
func TestAFailingLegFailsTheRun(t *testing.T) {
	_, err := New(&fakeExceptions{}, quiet(),
		&fakeLeg{leg: LegPlatform, available: true, data: LegData{Records: map[string]Record{}}},
		&fakeLeg{leg: LegProvider, available: true, err: errors.New("connection reset")},
	).RunThreeWay(context.Background(), profile(), time.Now().Add(-time.Hour), time.Now())

	if err == nil {
		t.Fatal("a leg that failed to read was treated as unavailable")
	}
}

func TestNoSourcesIsAnError(t *testing.T) {
	_, err := New(&fakeExceptions{}, quiet()).
		RunThreeWay(context.Background(), profile(), time.Now().Add(-time.Hour), time.Now())
	if !errors.Is(err, ErrNoSources) {
		t.Fatalf("want ErrNoSources, got %v", err)
	}
}

// ─── what a single leg can find ──────────────────────────────────────────────

// TestSingleLegExceptionsAreReported. An unresolved OUTCOME_UNKNOWN is visible in
// the platform leg alone. Requiring two legs to agree before reporting a break
// would mean a poll-only integration never surfaces them at all.
func TestSingleLegExceptionsAreReported(t *testing.T) {
	exceptions := &fakeExceptions{}
	result := run(t, exceptions, &fakeLeg{
		leg: LegPlatform, available: true,
		data: LegData{
			RecordCount: 3,
			Records:     map[string]Record{},
			Exceptions: []Exception{{
				Type: ExceptionUnresolvedOutcome, Materiality: "P1",
				SubjectReference: "inv-1",
				Description:      "timed out and never resolved",
			}},
		},
	})

	if result.DiscrepancyRecords != 1 {
		t.Fatalf("want 1 break, got %d", result.DiscrepancyRecords)
	}
	if len(exceptions.recorded) != 1 {
		t.Fatalf("the break was not persisted: %v", exceptions.recorded)
	}
	if exceptions.recorded[0].Materiality != "P1" {
		t.Errorf("an unresolved outcome was recorded %s, not P1", exceptions.recorded[0].Materiality)
	}
}

// ─── cross-leg comparison ────────────────────────────────────────────────────

func TestPlatformOnlyAndProviderOnlyAreBothBreaks(t *testing.T) {
	exceptions := &fakeExceptions{}
	result := run(t, exceptions,
		&fakeLeg{leg: LegPlatform, available: true, data: LegData{
			RecordCount: 2,
			Records: map[string]Record{
				"shared":        {Reference: "shared"},
				"platform-only": {Reference: "platform-only"},
			},
		}},
		&fakeLeg{leg: LegProvider, available: true, data: LegData{
			RecordCount: 2,
			Records: map[string]Record{
				"shared":        {Reference: "shared"},
				"provider-only": {Reference: "provider-only"},
			},
		}},
	)

	if result.MatchedRecords != 1 {
		t.Errorf("want 1 matched, got %d", result.MatchedRecords)
	}
	if result.DiscrepancyRecords != 2 {
		t.Fatalf("want 2 breaks, got %d", result.DiscrepancyRecords)
	}

	seen := map[ExceptionType]bool{}
	for _, e := range exceptions.recorded {
		seen[e.Type] = true
	}
	if !seen[ExceptionPlatformOnly] || !seen[ExceptionProviderOnly] {
		t.Errorf("both directions should be reported, got %v", seen)
	}
}

// TestProviderOnlyIsP1. An effect happened that ZoikoNex did not ask for or did
// not record, which is a worse position than one we asked for and cannot confirm.
func TestProviderOnlyIsP1(t *testing.T) {
	exceptions := &fakeExceptions{}
	run(t, exceptions,
		&fakeLeg{leg: LegPlatform, available: true, data: LegData{Records: map[string]Record{}}},
		&fakeLeg{leg: LegProvider, available: true, data: LegData{
			Records: map[string]Record{"orphan": {Reference: "orphan"}},
		}},
	)
	if len(exceptions.recorded) != 1 || exceptions.recorded[0].Materiality != "P1" {
		t.Fatalf("want one P1 provider-only break, got %v", exceptions.recorded)
	}
}

func TestValueMismatchCarriesTheVariance(t *testing.T) {
	exceptions := &fakeExceptions{}
	result := run(t, exceptions,
		&fakeLeg{leg: LegPlatform, available: true, data: LegData{
			RecordCount: 1,
			Records: map[string]Record{"ref": {
				Reference: "ref", AmountMinorUnits: amount(5000), CurrencyCode: "USD",
			}},
		}},
		&fakeLeg{leg: LegProvider, available: true, data: LegData{
			RecordCount: 1,
			Records: map[string]Record{"ref": {
				Reference: "ref", AmountMinorUnits: amount(4500), CurrencyCode: "USD",
			}},
		}},
	)

	if result.VarianceMinorUnits != 500 {
		t.Errorf("want a variance of 500 minor units, got %d", result.VarianceMinorUnits)
	}
	if len(exceptions.recorded) != 1 || exceptions.recorded[0].Type != ExceptionValueMismatch {
		t.Fatalf("want a value mismatch, got %v", exceptions.recorded)
	}
	if exceptions.recorded[0].VarianceMinorUnits == nil {
		t.Fatal("the variance was not carried onto the exception")
	}
}

// TestDifferentCurrenciesAreNotNetted is INT-REC-005: reconciliation compares
// native transaction currency, and netting across currencies would produce a
// number in no currency at all.
func TestDifferentCurrenciesAreNotNetted(t *testing.T) {
	exceptions := &fakeExceptions{}
	result := run(t, exceptions,
		&fakeLeg{leg: LegPlatform, available: true, data: LegData{
			RecordCount: 1,
			Records: map[string]Record{"ref": {
				Reference: "ref", AmountMinorUnits: amount(5000), CurrencyCode: "USD",
			}},
		}},
		&fakeLeg{leg: LegProvider, available: true, data: LegData{
			RecordCount: 1,
			Records: map[string]Record{"ref": {
				Reference: "ref", AmountMinorUnits: amount(5000), CurrencyCode: "GBP",
			}},
		}},
	)
	if result.VarianceMinorUnits != 0 {
		t.Errorf("amounts in different currencies produced a variance of %d", result.VarianceMinorUnits)
	}
}

// TestRecordsAreCountedNotMatchedWithoutASecondLeg. Reporting them as matched
// would assert agreement with a leg that was never read.
func TestRecordsAreCountedNotMatchedWithoutASecondLeg(t *testing.T) {
	result := run(t, &fakeExceptions{}, &fakeLeg{
		leg: LegPlatform, available: true,
		data: LegData{RecordCount: 42, Records: map[string]Record{
			"a": {Reference: "a"}, "b": {Reference: "b"},
		}},
	})

	if result.TotalRecords != 42 {
		t.Errorf("want 42 records counted, got %d", result.TotalRecords)
	}
	if result.MatchedRecords != 0 {
		t.Errorf("%d records were reported matched with only one leg read", result.MatchedRecords)
	}
}

// TestBreaksAreStillReportedWithoutAnExceptionStore — the count must not depend
// on persistence succeeding, or a storage fault would look like a clean run.
func TestBreaksAreStillReportedWithoutAnExceptionStore(t *testing.T) {
	result := run(t, nil, &fakeLeg{
		leg: LegPlatform, available: true,
		data: LegData{Records: map[string]Record{}, Exceptions: []Exception{
			{Type: ExceptionUnresolvedOutcome, Materiality: "P1", Description: "x"},
		}},
	})
	if result.DiscrepancyRecords != 1 {
		t.Fatalf("want the break still counted, got %d", result.DiscrepancyRecords)
	}
}

// ─── three legs, two different join keys ─────────────────────────────────────

// TestEachPairMatchesOnItsOwnKey is the modelling fact that would otherwise make
// a three-leg run match nothing.
//
// Platform and provider meet on the idempotency key, which travels to the
// provider and comes back on its event. The ledger has never seen it — a journal
// entry points at a payment aggregate the integration domain does not know about
// — but both carry the correlation id. So the pairings use different keys, and
// assuming one shared key would produce a full set of false breaks.
func TestEachPairMatchesOnItsOwnKey(t *testing.T) {
	exceptions := &fakeExceptions{}
	result := run(t, exceptions,
		&fakeLeg{leg: LegPlatform, available: true, data: LegData{
			RecordCount: 1,
			Records: map[string]Record{"idem-1": {
				Reference: "idem-1", CorrelationID: "corr-1",
			}},
		}},
		// Provider knows the idempotency key and nothing about correlation ids.
		&fakeLeg{leg: LegProvider, available: true, data: LegData{
			RecordCount: 1,
			Records:     map[string]Record{"idem-1": {Reference: "idem-1"}},
		}},
		// Ledger knows the correlation id and nothing about idempotency keys.
		&fakeLeg{leg: LegLedger, available: true, data: LegData{
			RecordCount: 1,
			Records:     map[string]Record{"corr-1": {CorrelationID: "corr-1"}},
		}},
	)

	if !result.FullyCovered() {
		t.Fatalf("three legs did not report full coverage: %v", result.LegsCompared)
	}
	if result.MatchedRecords != 1 {
		t.Errorf("want 1 platform/provider match, got %d", result.MatchedRecords)
	}
	if result.DiscrepancyRecords != 0 {
		t.Fatalf("agreement across all three legs produced %d breaks: %v",
			result.DiscrepancyRecords, exceptions.recorded)
	}
}

// TestAMissingLedgerEntryIsP1AndSaysSo. A platform record with no ledger entry is
// an effect that occurred with no financial record — a money question, and one
// whose description must not read like the provider case.
func TestAMissingLedgerEntryIsP1AndSaysSo(t *testing.T) {
	exceptions := &fakeExceptions{}
	run(t, exceptions,
		&fakeLeg{leg: LegPlatform, available: true, data: LegData{
			RecordCount: 1,
			Records:     map[string]Record{"idem-1": {Reference: "idem-1", CorrelationID: "corr-1"}},
		}},
		&fakeLeg{leg: LegLedger, available: true, data: LegData{Records: map[string]Record{}}},
	)

	if len(exceptions.recorded) != 1 {
		t.Fatalf("want 1 break, got %v", exceptions.recorded)
	}
	got := exceptions.recorded[0]
	if got.Materiality != "P1" {
		t.Errorf("a missing ledger entry is %s, want P1", got.Materiality)
	}
	if !strings.Contains(got.Description, "ledger") {
		t.Errorf("the break does not say which comparison found it: %q", got.Description)
	}
	if strings.Contains(got.Description, "provider") {
		t.Errorf("a ledger break is described as a provider one: %q", got.Description)
	}
}

// TestARecordWithNoKeyForAPairingIsNotABreak. An invocation with no correlation
// id cannot participate in the ledger pairing; counting it as missing would report
// an absent join key as an absent record, and every unkeyed row would become a
// false P1.
func TestARecordWithNoKeyForAPairingIsNotABreak(t *testing.T) {
	exceptions := &fakeExceptions{}
	run(t, exceptions,
		&fakeLeg{leg: LegPlatform, available: true, data: LegData{
			RecordCount: 2,
			Records: map[string]Record{
				"idem-1": {Reference: "idem-1", CorrelationID: "corr-1"},
				// No correlation id: invisible to the ledger pairing.
				"idem-2": {Reference: "idem-2"},
			},
		}},
		&fakeLeg{leg: LegLedger, available: true, data: LegData{
			RecordCount: 1,
			Records:     map[string]Record{"corr-1": {CorrelationID: "corr-1"}},
		}},
	)

	if len(exceptions.recorded) != 0 {
		t.Fatalf("an unkeyed record was reported as a break: %v", exceptions.recorded)
	}
}

// TestALedgerEntryNobodyCausedIsABreak — the orphan direction. Either it came
// from another path or the platform lost its record; both need a human.
func TestALedgerEntryNobodyCausedIsABreak(t *testing.T) {
	exceptions := &fakeExceptions{}
	run(t, exceptions,
		&fakeLeg{leg: LegPlatform, available: true, data: LegData{Records: map[string]Record{}}},
		&fakeLeg{leg: LegLedger, available: true, data: LegData{
			RecordCount: 1,
			Records:     map[string]Record{"corr-orphan": {CorrelationID: "corr-orphan"}},
		}},
	)

	if len(exceptions.recorded) != 1 {
		t.Fatalf("want 1 break, got %v", exceptions.recorded)
	}
	if exceptions.recorded[0].Type != ExceptionProviderOnly {
		t.Errorf("want the orphan classification, got %s", exceptions.recorded[0].Type)
	}
	if !strings.Contains(exceptions.recorded[0].Description, "ledger") {
		t.Errorf("the break does not name the ledger: %q", exceptions.recorded[0].Description)
	}
}

// TestMatchedRecordsReportsOneComparisonNotASumAcrossPairs. Summing agreement
// across two pairings could exceed TotalRecords and would mean nothing; the
// ledger pairing's findings live in breaks, where they are actionable.
func TestMatchedRecordsReportsOneComparisonNotASumAcrossPairs(t *testing.T) {
	result := run(t, &fakeExceptions{},
		&fakeLeg{leg: LegPlatform, available: true, data: LegData{
			RecordCount: 1,
			Records:     map[string]Record{"idem-1": {Reference: "idem-1", CorrelationID: "corr-1"}},
		}},
		&fakeLeg{leg: LegProvider, available: true, data: LegData{
			Records: map[string]Record{"idem-1": {Reference: "idem-1"}},
		}},
		&fakeLeg{leg: LegLedger, available: true, data: LegData{
			Records: map[string]Record{"corr-1": {CorrelationID: "corr-1"}},
		}},
	)

	if result.MatchedRecords > result.TotalRecords {
		t.Fatalf("matched (%d) exceeds total (%d); agreement was summed across pairings",
			result.MatchedRecords, result.TotalRecords)
	}
	if result.MatchedRecords != 1 {
		t.Errorf("want 1, got %d", result.MatchedRecords)
	}
}
