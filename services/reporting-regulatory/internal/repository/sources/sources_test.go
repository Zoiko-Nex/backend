package sources

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
)

func TestUnitSourcesRelayTheCallersTokenAndPeriod(t *testing.T) {
	var auths, queries []string
	mux := http.NewServeMux()
	reply := func(v any) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			auths = append(auths, r.Header.Get("Authorization"))
			queries = append(queries, r.URL.RawQuery)
			_ = json.NewEncoder(w).Encode(v)
		}
	}
	mux.HandleFunc("GET /v1/protection-requests/summary", reply(map[string]any{"received": 2}))
	mux.HandleFunc("GET /v1/protection-measures", reply(map[string]any{"data": []map[string]any{
		{"measure_id": "m1", "applies_to": "SIM_CHANGE"}, {"measure_id": "m2", "applies_to": "PORT_OUT"},
		{"measure_id": "m3", "applies_to": "BOTH"}}}))
	mux.HandleFunc("GET /v1/sim-change-outcomes", reply(map[string]any{"attempts": 1}))
	mux.HandleFunc("GET /v1/fraud-cases/sim-swap-metrics", reply(map[string]any{"cases_opened": 4}))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := New(Config{CustomerAccountURL: srv.URL + "/", IntegrationURL: srv.URL, FraudRiskURL: srv.URL}, srv.Client())
	ctx := contextkeys.WithBearerToken(context.Background(), "caller-token")
	from, to := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

	req, err := c.SIMChangeRequests(ctx, from, to)
	if err != nil || req.Received != 2 {
		t.Fatalf("%+v %v", req, err)
	}
	ms, err := c.Measures(ctx, from, to)
	if err != nil || len(ms) != 2 || ms[0].MeasureID != "m1" || ms[1].MeasureID != "m3" {
		t.Fatalf("measures for SIM changes only: %+v %v", ms, err)
	}
	if o, err := c.SIMChangeOutcomes(ctx, from, to); err != nil || o.Attempts != 1 {
		t.Fatalf("%+v %v", o, err)
	}
	if f, err := c.SIMSwapFraud(ctx, from, to); err != nil || f.CasesOpened != 4 {
		t.Fatalf("%+v %v", f, err)
	}
	for i, a := range auths {
		if a != "Bearer caller-token" || !strings.Contains(queries[i], "from=2026-12-01T00%3A00%3A00Z") {
			t.Fatalf("call %d: auth %q query %q", i, a, queries[i])
		}
	}
	if !strings.Contains(queries[0], "type=SIM_CHANGE") {
		t.Fatalf("summary type: %q", queries[0])
	}
}

func TestUnitSourcesFailWithoutATokenOrOnAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	c := New(Config{CustomerAccountURL: srv.URL, IntegrationURL: srv.URL, FraudRiskURL: srv.URL}, srv.Client())
	now := time.Now()
	if _, err := c.SIMSwapFraud(context.Background(), now, now.Add(time.Hour)); err == nil {
		t.Fatal("no token must fail")
	}
	ctx := contextkeys.WithBearerToken(context.Background(), "t")
	if _, err := c.SIMChangeOutcomes(ctx, now, now.Add(time.Hour)); err == nil {
		t.Fatal("403 must fail")
	}
	if (Config{CustomerAccountURL: "x", IntegrationURL: "y"}).Complete() {
		t.Fatal("incomplete config")
	}
}
