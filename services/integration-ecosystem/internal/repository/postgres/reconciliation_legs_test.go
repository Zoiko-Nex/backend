package postgres

import (
	"strings"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/invocation"
	recon "zoikonex/integration-ecosystem/internal/usecase/reconciliation"
)

// A provider that answers in the body (Nexus) records an uncertain write as
// OUTCOME_UNKNOWN, never TIMEOUT. Reconciliation must surface both until a final
// callback settles them.
func TestUnresolvedInvocation(t *testing.T) {
	cases := []struct {
		outcome string
		final   bool
		want    bool
	}{
		{invocation.OutcomeTimeout, false, true},
		{invocation.OutcomeOutcomeUnknown, false, true},
		{invocation.OutcomeOutcomeUnknown, true, false}, // a final callback settled it
		{invocation.OutcomeTimeout, true, false},
		{invocation.OutcomePending, false, false}, // a callback is still expected
		{invocation.OutcomeSuccess, false, false},
		{invocation.OutcomeProviderRejected, false, false},
		{invocation.OutcomeRateLimited, false, false}, // never left the process
		{invocation.OutcomeRejected, false, false},
	}
	for _, c := range cases {
		if got := unresolvedInvocation(c.outcome, c.final); got != c.want {
			t.Errorf("unresolvedInvocation(%s, final=%v) = %v, want %v", c.outcome, c.final, got, c.want)
		}
	}
}

// Every row must be judged by some run once it is old enough. Consecutive
// periods give consecutive aged windows, so nothing falls between two runs, and
// every row in a window is at least the grace window old at the period's end.
func TestAgedWindowLeavesNoGapBetweenRuns(t *testing.T) {
	end := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	period := time.Hour

	_, firstTo := agedWindow(end.Add(-period), end)
	secondFrom, secondTo := agedWindow(end, end.Add(period))
	if !firstTo.Equal(secondFrom) {
		t.Fatalf("gap between runs: first window ends %s, next starts %s", firstTo, secondFrom)
	}
	if end.Add(period).Sub(secondTo) < unresolvedGrace {
		t.Fatalf("window reaches rows younger than the grace window")
	}
}

// The subject reference is what lets a later run update the same exception
// instead of opening another, so it must not depend on when the run happened.
func TestUnsettledClaimExceptionIsStableAndP1(t *testing.T) {
	at := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	a := unsettledClaimException("c1", "key-1", at)
	b := unsettledClaimException("c1", "key-1", at)
	if a.SubjectReference != b.SubjectReference || a.SubjectReference != "claim:c1:key-1" {
		t.Fatalf("subject reference not stable: %q vs %q", a.SubjectReference, b.SubjectReference)
	}
	if a.Type != recon.ExceptionUnresolvedOutcome || a.Materiality != "P1" {
		t.Fatalf("stuck claim must be a P1 unresolved outcome, got %s %s", a.Type, a.Materiality)
	}
	if !strings.Contains(a.Description, "query provider state") {
		t.Fatalf("description must tell the operator to query provider state: %s", a.Description)
	}
}

func TestUnresolvedInvocationExceptionNamesOutcome(t *testing.T) {
	e := unresolvedInvocationException("inv-1", "nexus_subscriber_activate", invocation.OutcomeOutcomeUnknown, "k", time.Now())
	if e.SubjectReference != "inv-1" || e.Materiality != "P1" || !strings.Contains(e.Description, "OUTCOME_UNKNOWN") {
		t.Fatalf("unexpected exception: %+v", e)
	}
}

// A PENDING write past its deadline is as unknown as OUTCOME_UNKNOWN, keyed by
// the invocation so a later run updates the same exception, and must say
// whether anything at all arrived — the remedy differs.
func TestOverduePendingException(t *testing.T) {
	at := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	silent := overduePendingException("inv-1", "nexus_subscriber_activate", "k", at, 10*time.Minute, false)
	if silent.Type != recon.ExceptionUnresolvedOutcome || silent.Materiality != "P1" || silent.SubjectReference != "inv-1" {
		t.Fatalf("unexpected exception: %+v", silent)
	}
	for _, want := range []string{"10m0s", "no completing callback", "do not re-send", "allowlist"} {
		if !strings.Contains(silent.Description, want) {
			t.Errorf("description lacks %q: %s", want, silent.Description)
		}
	}
	held := overduePendingException("inv-2", "nexus_port_activate", "k", at, 72*time.Hour, true)
	if !strings.Contains(held.Description, "held") || strings.Contains(held.Description, "no completing callback") {
		t.Errorf("a held write must be described as held: %s", held.Description)
	}
}
