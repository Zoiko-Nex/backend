package ieclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	activationUC "zoikonex/order-management-provisioning/internal/usecase/activation"
)

func TestReadLine(t *testing.T) {
	status, answer := 200, `{"response":{"subscriber":{"msisdn_last4":"0100","iccid_last4":"0012"},"state":"ACTIVE","plan_reference":"P1"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/v1/token" {
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": jwtFor(zmTenant, zmBrand), "expires_in": 900})
			return
		}
		if r.URL.Path != "/v1/providers/provisioning/subscribers/lookup" {
			t.Errorf("called %s", r.URL.Path)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := New(srv.URL, srv.URL+"/oauth/v1/token", []Credential{{TenantID: zmTenant, BrandID: zmBrand, ClientID: "zm", ClientSecret: "s"}}, srv.Client())
	l, err := c.ReadLine(context.Background(), zmTenant, zmBrand, "8999000000000000012")
	if err != nil || l.State != "ACTIVE" || l.MSISDNLast4 != "0100" || l.PlanReference != "P1" || l.NotFound {
		t.Fatalf("%+v %v", l, err)
	}
	if _, err := c.ReadLine(context.Background(), zmTenant, zmBrand, "8999000000000000099"); !errors.Is(err, activationUC.ErrGatewayUnavailable) {
		t.Errorf("an answer about another SIM was taken: %v", err)
	}
	status, answer = 404, `{"code":"RESOURCE_NOT_FOUND","message":"no such line"}`
	if l, err := c.ReadLine(context.Background(), zmTenant, zmBrand, "8999000000000000012"); err != nil || !l.NotFound {
		t.Errorf("not found: %+v %v", l, err)
	}
	status, answer = 503, `{"code":"PROVIDER_UNAVAILABLE"}`
	if _, err := c.ReadLine(context.Background(), zmTenant, zmBrand, "8999000000000000012"); err == nil {
		t.Error("a failed read must not say anything about the line")
	}
}
