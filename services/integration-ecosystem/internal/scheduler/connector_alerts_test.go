package scheduler

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

var (
	alertFrom = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	alertTo   = alertFrom.Add(15 * time.Minute)
)

func TestConnectorAlertsFor_NoSignalNoAlert(t *testing.T) {
	got := ConnectorAlertsFor(ConnectorSignals{TenantID: "t", ConnectorID: "c", ProviderName: "nexus"}, alertFrom, alertTo)
	if len(got) != 0 {
		t.Fatalf("a quiet connector raised %d alert(s): %+v", len(got), got)
	}
}

func TestConnectorAlertsFor_EachSignalItsOwnSeverity(t *testing.T) {
	s := ConnectorSignals{
		TenantID: "t", ConnectorID: "c1", ConnectorName: "Zoiko Mobile — Nexus", ProviderName: "nexus",
		LimiterRefusals: 3, ProviderThrottled: 1, AuthFailures: 2, Unmapped: 4,
		BreakerOpen: 5, BulkheadFull: 6, RefusedCallbackSources: []string{"198.51.100.7"},
	}
	got := ConnectorAlertsFor(s, alertFrom, alertTo)
	want := map[string]string{
		"Provider refused credentials":                               "P1",
		"Provider throttled calls our rate policies allowed":         "P1",
		"Traffic reached the provider's rate limit":                  "P3",
		"Provider answers not in the result-code registry":           "P3",
		"Provider failing: calls suspended by the circuit breaker":   "P1",
		"Provider calls reached the concurrency limit":               "P3",
		"Provider callbacks refused: source address not allowlisted": "P1",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d alerts, want %d: %+v", len(got), len(want), got)
	}
	for _, a := range got {
		prefix := strings.SplitN(a.Title, " — ", 2)[0]
		sev, ok := want[prefix]
		if !ok {
			t.Fatalf("unexpected alert %q", a.Title)
		}
		if a.Severity != sev {
			t.Errorf("%q severity = %s, want %s", prefix, a.Severity, sev)
		}
		if a.TenantID != "t" || a.Partner != "nexus" {
			t.Errorf("%q scoped to %s/%s", prefix, a.TenantID, a.Partner)
		}
		if !strings.Contains(a.Title, "(c1)") {
			t.Errorf("%q does not name the connector", a.Title)
		}
	}
}

// The title is the dedupe key for an open incident, so it must not change while
// the condition persists: no counts, no timestamps.
func TestConnectorAlertsFor_TitleStableAcrossWindows(t *testing.T) {
	a := ConnectorAlertsFor(ConnectorSignals{TenantID: "t", ConnectorID: "c", ProviderThrottled: 1}, alertFrom, alertTo)
	b := ConnectorAlertsFor(ConnectorSignals{TenantID: "t", ConnectorID: "c", ProviderThrottled: 40}, alertTo, alertTo.Add(time.Hour))
	if a[0].Title != b[0].Title {
		t.Fatalf("title changed between windows: %q vs %q", a[0].Title, b[0].Title)
	}
}

func TestConnectorAlertsFor_TitleFitsColumn(t *testing.T) {
	s := ConnectorSignals{TenantID: "t", ConnectorID: "00000000-0000-0000-0000-000000000000",
		ConnectorName: strings.Repeat("n", 400), ProviderThrottled: 1}
	for _, a := range ConnectorAlertsFor(s, alertFrom, alertTo) {
		if n := len([]rune(a.Title)); n > 255 {
			t.Fatalf("title is %d characters; incidents.title is VARCHAR(255)", n)
		}
	}
}

type fakeSignals struct {
	windows [][2]time.Time
	out     []ConnectorSignals
	err     error
}

func (f *fakeSignals) ConnectorSignals(_ context.Context, from, to time.Time) ([]ConnectorSignals, error) {
	f.windows = append(f.windows, [2]time.Time{from, to})
	return f.out, f.err
}

type fakeOnce struct{ titles []string }

func (f *fakeOnce) RaiseIncidentOnce(_ context.Context, _, _, _, title, _ string) (bool, error) {
	f.titles = append(f.titles, title)
	return true, nil
}

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// Consecutive evaluations cover consecutive windows; a failed read does not
// advance the window, so the next evaluation covers what the failed one missed.
func TestConnectorAlertRunner_WindowsAreContiguous(t *testing.T) {
	src := &fakeSignals{}
	r := NewConnectorAlertRunner(15*time.Minute, src, &fakeOnce{}, quietLogger())
	clock := alertFrom
	r.now = func() time.Time { return clock }

	r.Evaluate(context.Background())
	clock = clock.Add(15 * time.Minute)
	src.err = errors.New("db down")
	r.Evaluate(context.Background())
	clock = clock.Add(15 * time.Minute)
	src.err = nil
	r.Evaluate(context.Background())

	if len(src.windows) != 3 {
		t.Fatalf("got %d reads", len(src.windows))
	}
	if !src.windows[0][0].Equal(alertFrom.Add(-15 * time.Minute)) {
		t.Errorf("first window starts %s, want one interval back", src.windows[0][0])
	}
	if !src.windows[2][0].Equal(src.windows[0][1]) {
		t.Errorf("window after a failed read starts %s, want %s", src.windows[2][0], src.windows[0][1])
	}
}

func TestConnectorAlertRunner_RaisesForSignals(t *testing.T) {
	src := &fakeSignals{out: []ConnectorSignals{{TenantID: "t", ConnectorID: "c", AuthFailures: 1}}}
	inc := &fakeOnce{}
	r := NewConnectorAlertRunner(time.Minute, src, inc, quietLogger())
	r.Evaluate(context.Background())
	if len(inc.titles) != 1 || !strings.HasPrefix(inc.titles[0], "Provider refused credentials") {
		t.Fatalf("raised %v", inc.titles)
	}
}

// The refused-callback alert names the addresses so on-call can ask the
// provider about them, and tells them not to allowlist an address on sight.
func TestConnectorAlertsFor_RefusedCallbacksNameSourcesNotCounts(t *testing.T) {
	a := ConnectorAlertsFor(ConnectorSignals{TenantID: "t", ConnectorID: "c",
		RefusedCallbackSources: []string{"198.51.100.7", "198.51.100.8"}}, alertFrom, alertTo)
	if len(a) != 1 || a[0].Severity != "P1" {
		t.Fatalf("alerts = %+v", a)
	}
	for _, want := range []string{"198.51.100.7, 198.51.100.8", "Do NOT add an address", "/v1/connectors/c/callback-refusals"} {
		if !strings.Contains(a[0].Description, want) {
			t.Errorf("description lacks %q: %s", want, a[0].Description)
		}
	}
	if strings.Contains(a[0].Title, "198.51") {
		t.Errorf("title carries an address, so it would change as sources change: %q", a[0].Title)
	}
}
