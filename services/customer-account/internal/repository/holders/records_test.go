package holders

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"

	"zoikonex/customer-account/internal/domain/record"
)

func TestFill(t *testing.T) {
	down := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer := map[string]string{
			"/token":                              `{"access_token":"t","expires_in":600}`,
			"/v1/customer-records/c/orders":       `{"items":[{"id":"o1","order_type":"NEW_SERVICE","status":"FAILED","failure_reason":"raw carrier text"}]}`,
			"/v1/customer-records/c/sims":         `{"items":[{"id":"s1","iccid":"8901240100000001234","msisdn":"16465550100","status":"ACTIVATED","imsi":"310"}]}`,
			"/v1/customer-records/c/line-actions": `{"line_actions":[{"line_action_id":"a1","kind":"CHANGE_SIM","iccid":"8901240100000001234","new_iccid":"8901240100000005678","status":"SENT"}]}`,
			"/v1/customer-records/c/shipments":    `{"shipments":[{"shipment_id":"b1","iccid":"8901240100000009999","status":"SENT","customer_id":"c"}]}`,
			"/v1/customer-records/c":              `{"bills":[{"invoice_number":"INV-1","outstanding_minor_units":500}],"plans":[{"plan_name":"Flex"}]}`,
			"/v1/customer-records/payments":       `{"data":[{"payment_intent_id":"` + r.URL.Query().Get("account_id") + `","created_at":"2026-12-0` + r.URL.Query().Get("account_id") + `T00:00:00Z","payment_method_token":"secret"}]}`,
			"/v1/customer-records/c/fraud-cases":  `{"cases":[{"id":"f1","case_type":"SIM_SWAP_FRAUD","status":"OPEN"}]}`,
		}[r.URL.Path]
		if answer == "" || (down && strings.HasSuffix(r.URL.Path, "payments")) || (r.URL.Path != "/token" && r.Header.Get("X-Tenant-ID") != "ten") {
			w.WriteHeader(500)
			return
		}
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	s := serviceclient.New(serviceclient.Config{BaseURL: srv.URL, TokenURL: srv.URL + "/token", ClientID: "c", ClientSecret: "s"}, nil)
	c := Client{Orders: s, Billing: s, Payments: s, Fraud: s}

	var r record.Record
	c.Fill(context.Background(), "ten", "c", []string{"1", "2"}, true, &r)
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	for _, want := range []string{`"masked_iccid":"***1234"`, `"msisdn":"16465550100"`, `"sim_id":"s1"`, `"new_masked_iccid":"***5678"`, `"masked_iccid":"***9999"`, `"invoice_number":"INV-1"`, `"plan_name":"Flex"`, `"SIM_SWAP_FRAUD"`, `"missing":[]`, `"requests":[]`} {
		if !strings.Contains(out, want) {
			t.Errorf("no %s in %s", want, out)
		}
	}
	for _, not := range []string{"890124010", "secret", "raw carrier", "310"} {
		if strings.Contains(out, not) {
			t.Errorf("%s is shown", not)
		}
	}
	if len(r.Payments) != 2 || r.Payments[0].ID != "2" {
		t.Errorf("payments %+v", r.Payments)
	}

	down, r = true, record.Record{}
	c.Fill(context.Background(), "ten", "c", []string{"1"}, false, &r)
	if len(r.Missing) != 1 || r.Missing[0] != "payments" || len(r.Orders) != 1 || len(r.Fraud) != 0 {
		t.Errorf("payments down: %+v", r)
	}
}
