package integration

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
)

func TestUnitUsageIsReadWithTheCallersToken(t *testing.T) {
	var auth string
	var body map[string]map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/providers/provisioning/subscribers/usage" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		auth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(`{"response":{"subscriber":{"msisdn_last4":"5555"},"read_at":"2026-12-19T07:00:00Z",
			"buckets":[{"category":"DATA","scope":"HOME","limit":{"amount":"50","unit":"GB"},"used":{"amount":"0","unit":"B"},
			"remaining":{"amount":"50","unit":"GB"},"blocked":false,"auto_renew":true,"provider_reference":"NC_DO_B"}]},
			"provider":"nexus","contract_version":"1.0.0","invocation_id":"11111111-1111-1111-1111-111111111111"}`))
	}))
	defer srv.Close()
	g := NewUsageGateway(srv.URL+"/", srv.Client())
	ctx := contextkeys.WithBearerToken(context.Background(), "caller")
	got, err := g.ReadUsage(ctx, "5553335555", "89012401871155566664")
	if err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer caller" || body["subscriber"]["msisdn"] != "5553335555" || body["subscriber"]["iccid"] != "89012401871155566664" {
		t.Fatalf("auth %q body %v", auth, body)
	}
	if got.Provider != "nexus" || got.InvocationID == "" || len(got.Buckets) != 1 || got.Buckets[0].Limit.Amount != "50" ||
		!got.Buckets[0].AutoRenew || got.ReadAt.IsZero() {
		t.Fatalf("%+v", got)
	}
}

func TestUnitUsageFailuresAreGatewayErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"code":"DECLINED","message":"106"}`))
	}))
	defer srv.Close()
	g := NewUsageGateway(srv.URL, srv.Client())
	if _, err := g.ReadUsage(context.Background(), "5553335555", "89012401871155566664"); !errors.Is(err, ErrGateway) {
		t.Fatalf("no token: %v", err)
	}
	ctx := contextkeys.WithBearerToken(context.Background(), "t")
	if _, err := g.ReadUsage(ctx, "5553335555", "89012401871155566664"); !errors.Is(err, ErrGateway) {
		t.Fatalf("422: %v", err)
	}
}
