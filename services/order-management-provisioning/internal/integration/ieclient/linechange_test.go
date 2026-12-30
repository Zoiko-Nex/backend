package ieclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"zoikonex/order-management-provisioning/internal/domain/lineaction"
)

func TestLineChangeSendsTheActionOnceUnderItsOwnID(t *testing.T) {
	var got []map[string]any
	var keys []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/v1/token" {
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": jwtFor(zmTenant, zmBrand), "expires_in": 900})
			return
		}
		body := map[string]any{"path": r.URL.Path}
		_ = json.NewDecoder(r.Body).Decode(&body)
		got, keys = append(got, body), append(keys, r.Header.Get("Idempotency-Key"))
		_, _ = w.Write([]byte(`{"status":"CONFIRMED","confirmed_by":"SUBSCRIBER_LOOKUP","response":{"provider_reference":"ZN1"}}`))
	}))
	defer srv.Close()
	c := New(srv.URL, srv.URL+"/oauth/v1/token", []Credential{{TenantID: zmTenant, BrandID: zmBrand, ClientID: "zm", ClientSecret: "s"}}, srv.Client())
	for kind, change := range map[string]string{lineaction.Suspend: "SUSPEND", lineaction.Resume: "RESTORE", lineaction.TurnOff: "TERMINATE",
		lineaction.ChangeSIM: "CHANGE_SIM", lineaction.ChangePlan: "CHANGE_PLAN"} {
		got, keys = nil, nil
		a := &lineaction.Action{ID: "act-1", TenantID: zmTenant, BrandID: zmBrand, Kind: kind, MSISDN: "2065550100", ICCID: "890", Reason: "why"}
		ref, err := c.ChangeLine(context.Background(), a)
		if err != nil || ref != "ZN1" {
			t.Fatalf("%s: %q, %v", kind, ref, err)
		}
		st, err := c.LineChangeStatus(context.Background(), a)
		if err != nil || st.Status != "CONFIRMED" {
			t.Fatalf("%s: %+v, %v", kind, st, err)
		}
		if got[0]["path"] != "/v1/providers/provisioning/subscribers/change" || got[1]["path"] != "/v1/providers/provisioning/subscribers/change-status" ||
			got[0]["change"] != change || got[1]["change"] != change || got[0]["reason"] != "why" || keys[0] != "act-1" ||
			got[0]["idempotency_key"] != "act-1" || got[1]["idempotency_key"] != "act-1" {
			t.Errorf("%s: %v %v", kind, got, keys)
		}
	}
}
