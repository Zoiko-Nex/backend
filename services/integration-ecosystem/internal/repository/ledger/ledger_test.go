package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/scheduler"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func profile() scheduler.ProfileDef {
	return scheduler.ProfileDef{ProfileID: "prof-1", TenantID: "tenant-a", IntervalHours: 24}
}

// serve returns a ledger stub answering with body.
func serve(t *testing.T, status int, body any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestUnconfiguredLegIsUnavailableNotFailing.
//
// The engine is built around this: an unavailable leg means the run compares what
// it has and is recorded INCOMPLETE_COVERAGE. Returning true and failing the fetch
// would turn a deployment that simply has no token into a stream of failed
// reconciliation runs.
func TestUnconfiguredLegIsUnavailableNotFailing(t *testing.T) {
	cases := map[string]*LegSource{
		"no url and no token": New("", "", nil, quiet()),
		"url but no token":    New("https://ledger", "", nil, quiet()),
		"token but no url":    New("", "tok", nil, quiet()),
		"whitespace only":     New("   ", "   ", nil, quiet()),
	}
	for name, source := range cases {
		t.Run(name, func(t *testing.T) {
			if source.Available(context.Background()) {
				t.Error("reported available while unconfigured")
			}
		})
	}

	if !New("https://ledger", "tok", nil, quiet()).Available(context.Background()) {
		t.Error("a fully configured leg reported unavailable")
	}
}

// TestAvailableDoesNotProbeTheService.
//
// A reachability check would make coverage depend on a transient network
// condition, so a momentary blip would silently downgrade a three-way run to a
// two-way one — exactly the distinction coverage exists to preserve.
func TestAvailableDoesNotProbeTheService(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	source := New(srv.URL, "tok", srv.Client(), quiet())
	for i := 0; i < 5; i++ {
		if !source.Available(context.Background()) {
			t.Fatal("configured leg reported unavailable")
		}
	}
	if calls != 0 {
		t.Fatalf("Available made %d network calls", calls)
	}
}

// TestTruncatedWindowIsAFailure. A reconciliation over a truncated window would
// report completeness against data it did not have.
func TestTruncatedWindowIsAFailure(t *testing.T) {
	srv := serve(t, http.StatusOK, map[string]any{
		"journal_entries": []map[string]any{},
		"count":           0,
		"truncated":       true,
	})

	_, err := New(srv.URL, "tok", srv.Client(), quiet()).
		Fetch(context.Background(), profile(), time.Now().Add(-time.Hour), time.Now())
	if !errors.Is(err, ErrTruncated) {
		t.Fatalf("want ErrTruncated, got %v", err)
	}
}

// TestRejectedServiceTokenIsDistinguished — the remedy is an operator action, not
// a retry, so it must not read like a transport failure.
func TestRejectedServiceTokenIsDistinguished(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
		}))
		_, err := New(srv.URL, "tok", srv.Client(), quiet()).
			Fetch(context.Background(), profile(), time.Now().Add(-time.Hour), time.Now())
		srv.Close()

		if err == nil {
			t.Fatalf("HTTP %d was not reported", status)
		}
		if !strings.Contains(err.Error(), "service token rejected") {
			t.Errorf("HTTP %d reads as something other than a credential problem: %v", status, err)
		}
	}
}

// TestEntriesAreKeyedByCorrelationID. The ledger has never seen an idempotency
// key; the correlation id is the only thing both domains carry.
func TestEntriesAreKeyedByCorrelationID(t *testing.T) {
	srv := serve(t, http.StatusOK, map[string]any{
		"journal_entries": []map[string]any{{
			"journal_entry_id":         "je-1",
			"entry_type":               "PAYMENT",
			"source_aggregate_type":    "Payment",
			"source_aggregate_id":      "pay-1",
			"total_debit_minor_units":  4999,
			"total_credit_minor_units": 4999,
			"currency_code":            "GBP",
			"correlation_id":           "corr-1",
			"posted_at":                time.Now().UTC().Format(time.RFC3339),
		}},
		"count": 1,
	})

	data, err := New(srv.URL, "tok", srv.Client(), quiet()).
		Fetch(context.Background(), profile(), time.Now().Add(-time.Hour), time.Now())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	record, present := data.Records["corr-1"]
	if !present {
		t.Fatalf("entry not keyed by correlation id: %v", data.Records)
	}
	if record.CorrelationID != "corr-1" {
		t.Errorf("correlation id not carried: %q", record.CorrelationID)
	}
	if record.AmountMinorUnits == nil || *record.AmountMinorUnits != 4999 {
		t.Errorf("amount not carried: %v", record.AmountMinorUnits)
	}
	if record.CurrencyCode != "GBP" {
		t.Errorf("currency not carried: %q", record.CurrencyCode)
	}
}

// TestAnEntryWithNoCorrelationIDIsCountedAndReported.
//
// It cannot be matched, so it is excluded from the comparison — but silently
// dropping it would present a partial match as a full one.
func TestAnEntryWithNoCorrelationIDIsCountedAndReported(t *testing.T) {
	srv := serve(t, http.StatusOK, map[string]any{
		"journal_entries": []map[string]any{
			{"journal_entry_id": "je-1", "correlation_id": "corr-1",
				"total_debit_minor_units": 100, "total_credit_minor_units": 100, "currency_code": "USD",
				"posted_at": time.Now().UTC().Format(time.RFC3339)},
			{"journal_entry_id": "je-2", "correlation_id": "",
				"total_debit_minor_units": 100, "total_credit_minor_units": 100, "currency_code": "USD",
				"posted_at": time.Now().UTC().Format(time.RFC3339)},
		},
		"count": 2,
	})

	data, err := New(srv.URL, "tok", srv.Client(), quiet()).
		Fetch(context.Background(), profile(), time.Now().Add(-time.Hour), time.Now())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if data.RecordCount != 2 {
		t.Errorf("want both entries counted for completeness, got %d", data.RecordCount)
	}
	if len(data.Records) != 1 {
		t.Errorf("want 1 matchable record, got %d", len(data.Records))
	}
	if len(data.Exceptions) != 1 {
		t.Fatalf("the excluded entry was not reported: %v", data.Exceptions)
	}
	if !strings.Contains(data.Exceptions[0].Description, "correlation id") {
		t.Errorf("the exception does not say why the entry was excluded: %q",
			data.Exceptions[0].Description)
	}
}

// TestAnUnbalancedEntryIsAP1Break. Debit equals credit by CHECK constraint in the
// ledger, so this should be impossible — which is exactly why a reconciler, the
// thing that is looking, should say so if it ever is not.
func TestAnUnbalancedEntryIsAP1Break(t *testing.T) {
	srv := serve(t, http.StatusOK, map[string]any{
		"journal_entries": []map[string]any{{
			"journal_entry_id":         "je-bad",
			"total_debit_minor_units":  5000,
			"total_credit_minor_units": 4000,
			"currency_code":            "USD",
			"correlation_id":           "corr-1",
			"posted_at":                time.Now().UTC().Format(time.RFC3339),
		}},
		"count": 1,
	})

	data, err := New(srv.URL, "tok", srv.Client(), quiet()).
		Fetch(context.Background(), profile(), time.Now().Add(-time.Hour), time.Now())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(data.Exceptions) != 1 {
		t.Fatalf("an unbalanced entry produced %d exceptions", len(data.Exceptions))
	}
	if data.Exceptions[0].Materiality != "P1" {
		t.Errorf("want P1, got %s", data.Exceptions[0].Materiality)
	}
	if data.Exceptions[0].VarianceMinorUnits == nil || *data.Exceptions[0].VarianceMinorUnits != 1000 {
		t.Errorf("variance not carried: %v", data.Exceptions[0].VarianceMinorUnits)
	}
}

// TestTheWindowIsSentAsRFC3339 — the ledger parses RFC3339 and rejects anything
// else, so a formatting mistake here fails every run.
func TestTheWindowIsSentAsRFC3339(t *testing.T) {
	var gotFrom, gotTo string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotFrom = r.URL.Query().Get("from")
		gotTo = r.URL.Query().Get("to")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"journal_entries":[],"count":0}`))
	}))
	defer srv.Close()

	from := time.Date(2026, 8, 31, 6, 0, 0, 0, time.UTC)
	to := from.Add(6 * time.Hour)
	if _, err := New(srv.URL, "tok", srv.Client(), quiet()).
		Fetch(context.Background(), profile(), from, to); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if _, err := time.Parse(time.RFC3339, gotFrom); err != nil {
		t.Errorf("from is not RFC3339: %q", gotFrom)
	}
	if _, err := time.Parse(time.RFC3339, gotTo); err != nil {
		t.Errorf("to is not RFC3339: %q", gotTo)
	}
}

func TestNonOKStatusIsReported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	if _, err := New(srv.URL, "tok", srv.Client(), quiet()).
		Fetch(context.Background(), profile(), time.Now().Add(-time.Hour), time.Now()); err == nil {
		t.Fatal("a 500 was treated as an empty ledger")
	}
}
