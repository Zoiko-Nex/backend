package holders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"

	"zoikonex/customer-account/internal/domain/record"
)

func TestLines(t *testing.T) {
	status, code := 200, ""
	var calls []string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"t","expires_in":600}`))
			return
		}
		calls, body = append(calls, r.Method+" "+r.URL.Path), nil
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `{"code":%q,"status":"ACTIVATED","line_references":["x"],"plan":{"subscription_id":"p1"},"suspended_for_missed_payment":true}`, code)
	}))
	defer srv.Close()
	s := serviceclient.New(serviceclient.Config{BaseURL: srv.URL, TokenURL: srv.URL + "/token", ClientID: "c", ClientSecret: "s"}, nil)
	c, ctx := Client{Orders: s, Billing: s, Carrier: s}, context.Background()

	l, err := c.Line(ctx, "ten", "cust", "sim")
	if err != nil || l.Status != "ACTIVATED" || len(l.References) != 1 {
		t.Fatalf("%+v, %v", l, err)
	}
	p, err := c.LinePlan(ctx, "ten", "cust", l.References, "", "")
	if err != nil || p.Plan.ID != "p1" || !p.MissedPayment || p.NewPlan != nil {
		t.Fatalf("%+v, %v", p, err)
	}
	if _, err := c.LineUsage(ctx, "ten", "cust", "sim"); err != nil {
		t.Fatal(err)
	}
	if err := c.ChangeLine(ctx, "ten", "cust", record.LineRequest{Kind: "SUSPEND", ToldMonthly: 5, ToldCurrency: "USD"}); err != nil {
		t.Fatal(err)
	}
	if _, told := body["told_monthly_minor_units"]; told || body["kind"] != "SUSPEND" {
		t.Errorf("sent %v", body)
	}
	if err := c.CloseLineAction(ctx, "ten", "cust", "act", "why", "me"); err != nil || body["actor"] != "me" {
		t.Errorf("%v, %v", body, err)
	}
	want := []string{"GET /v1/customer-records/cust/lines/sim", "POST /v1/line-plans", "GET /v1/customer-records/cust/lines/sim/usage", "POST /v1/customer-records/cust/line-actions", "POST /v1/customer-records/cust/line-actions/act/close"}
	if fmt.Sprint(calls) != fmt.Sprint(want) {
		t.Errorf("calls %v", calls)
	}
	for _, f := range []struct {
		status int
		code   string
		want   error
	}{{409, "LINE_ACTION_OPEN", record.ErrLineChange}, {404, "NOT_FOUND", record.ErrNoLine}, {400, "INVALID_INPUT", record.ErrInvalid},
		{503, "EVIDENCE_UNAVAILABLE", record.ErrLineEvidence}, {502, "CARRIER_UNAVAILABLE", record.ErrUsage}, {500, "", record.ErrLineService}} {
		status, code = f.status, f.code
		if err := c.ChangeLine(ctx, "ten", "cust", record.LineRequest{}); !errors.Is(err, f.want) {
			t.Errorf("%d %s: %v", f.status, f.code, err)
		}
	}
}
