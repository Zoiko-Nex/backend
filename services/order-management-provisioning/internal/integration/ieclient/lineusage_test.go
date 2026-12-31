package ieclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"zoikonex/order-management-provisioning/internal/domain/lineaction"
)

func TestLineUsageIsOfTheLineAskedAbout(t *testing.T) {
	status, answer := http.StatusOK, ""
	var asked map[string]map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/v1/token" {
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": jwtFor(zmTenant, zmBrand), "expires_in": 900})
			return
		}
		if r.URL.Path != "/v1/providers/provisioning/subscribers/usage" {
			t.Errorf("called %s", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&asked)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := New(srv.URL, srv.URL+"/oauth/v1/token", []Credential{{TenantID: zmTenant, BrandID: zmBrand, ClientID: "zm", ClientSecret: "s"}}, srv.Client())
	l := &lineaction.Line{TenantID: zmTenant, BrandID: zmBrand, MSISDN: "2065550100", ICCID: "8901240000000001234"}

	answer = `{"response":{"subscriber":{"iccid_last4":"1234"},"read_at":"2026-12-31T07:00:00Z","buckets":[{"category":"DATA","scope":"HOME",
		"limit":{"amount":"5","unit":"GB"},"used":{"amount":"511.857","unit":"MB"},"remaining":{"amount":"4.5","unit":"GB"}}]}}`
	u, err := c.LineUsage(context.Background(), l)
	if err != nil || len(u.Allowances) != 1 || u.Allowances[0].Used.Amount != "511.857" || u.ReadAt.IsZero() {
		t.Fatalf("%+v, %v", u, err)
	}
	if asked["subscriber"]["msisdn"] != l.MSISDN || asked["subscriber"]["iccid"] != l.ICCID {
		t.Errorf("asked %v", asked)
	}
	for name, bad := range map[string]struct {
		status int
		answer string
	}{
		"another SIM": {200, `{"response":{"subscriber":{"iccid_last4":"9999"},"read_at":"2026-12-31T07:00:00Z"}}`},
		"no time":     {200, `{"response":{"subscriber":{"iccid_last4":"1234"}}}`},
		"refused":     {422, `{"code":"DECLINED"}`},
	} {
		status, answer = bad.status, bad.answer
		if _, err := c.LineUsage(context.Background(), l); !errors.Is(err, lineaction.ErrUsageUnread) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
