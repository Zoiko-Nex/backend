package upstream

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
	dom "zoikonex/dunning-collections-disputes/internal/domain/missedpayment"
)

// client answers the token request, then whatever the test's handler does.
func client(t *testing.T, h http.HandlerFunc) *serviceclient.Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"access_token":"t","token_type":"Bearer","expires_in":300}`))
	})
	mux.HandleFunc("/", h)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return serviceclient.New(serviceclient.Config{BaseURL: srv.URL, TokenURL: srv.URL + "/token", ClientID: "c", ClientSecret: "s"}, nil)
}

func TestUnpaidReadsEveryPageOrFails(t *testing.T) {
	pages := map[string]string{"": `{"bills":[{"invoice_id":"a"},{"invoice_id":"b"}]}`, "b": `{"bills":[{"invoice_id":"c","outstanding_minor_units":5}]}`, "c": `{"bills":[]}`}
	b := Bills{client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Tenant-ID") != "tenant" || r.URL.Query().Get("brand_id") != "brand" {
			t.Errorf("asked for %s %s", r.Header.Get("X-Tenant-ID"), r.URL)
		}
		_, _ = w.Write([]byte(pages[r.URL.Query().Get("after")]))
	})}
	got, err := b.Unpaid(context.Background(), "tenant", "brand", "")
	if err != nil || len(got) != 3 || got[2].Outstanding != 5 {
		t.Fatalf("%+v %v", got, err)
	}
	pages["b"] = `{}`
	if got, err := b.Unpaid(context.Background(), "tenant", "brand", ""); err == nil {
		t.Fatalf("half a list passed as the whole: %+v", got)
	}
}

func TestHeldNeverGuesses(t *testing.T) {
	answer := func(s string) *serviceclient.Client {
		return client(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(s)) })
	}
	yes, no, blank := answer(`{"held":true}`), answer(`{"held":false}`), answer(`{}`)
	for name, c := range map[string]struct {
		r    Reviews
		want bool
		ok   bool
	}{
		"neither": {Reviews{no, no}, false, true}, "fraud": {Reviews{yes, no}, true, true}, "account": {Reviews{no, yes}, true, true},
		"no answer": {Reviews{no, blank}, false, false},
	} {
		if got, err := c.r.Held(context.Background(), "t", "a", "c"); got != c.want || (err == nil) != c.ok {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
}

// The body is what customer-account's TestRequestBodyFromDunning reads.
func TestNoticeBodyAndAnswer(t *testing.T) {
	answer, body := `{"message_id":"m","status":"ACCEPTED","reason":"","accepted_at":"2027-01-02T17:00:00Z"}`, ""
	n := Notices{client(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = r.Header.Get("X-Tenant-ID") + " " + r.URL.Path + " " + string(b)
		_, _ = w.Write([]byte(answer))
	})}
	on := time.Date(2027, 1, 8, 0, 0, 0, 0, time.UTC)
	c := &dom.Case{TenantID: "tenant", BrandID: "b", Bill: dom.Bill{InvoiceNumber: "INV-1", AccountID: "a", Outstanding: 2200, CurrencyCode: "USD"}}
	got, err := n.Send(context.Background(), c, dom.Notice{Reference: "r", Kind: dom.WarnMessage, SuspendOn: &on})
	if err != nil || got.Status != dom.NoticeAccepted || got.AcceptedAt == nil || got.MessageID != "m" {
		t.Fatalf("%+v %v", got, err)
	}
	if want := `tenant /v1/message-requests {"account_id":"a","brand_id":"b","facts":{"amount_due_minor_units":2200,"currency_code":"USD","invoice_number":"INV-1","suspend_on":"2027-01-08"},"kind":"PAYMENT_WARNING","reference":"r"}`; strings.TrimSpace(body) != want {
		t.Errorf("sent %s", body)
	}
	answer = `{}`
	if _, err := n.Send(context.Background(), c, dom.Notice{}); err == nil {
		t.Error("an empty answer passed as sent")
	}
}

// The body is what billing's TestFeeEventBodyFromDunning reads.
func TestLateFeeBodyAndAnswer(t *testing.T) {
	answer, body := "", ""
	f := Fees{client(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = r.Header.Get("X-Tenant-ID") + " " + r.URL.Path + " " + string(b)
		_, _ = w.Write([]byte(answer))
	})}
	for _, c := range []struct {
		answer string
		want   dom.LateFee
		ok     bool
	}{
		{`{"charged":true,"fee":{"fee_charge_id":"f","amount_minor_units":500}}`, dom.LateFee{ID: "f", Amount: 500}, true},
		{`{"charged":false,"reason":"OFF"}`, dom.LateFee{Reason: "OFF"}, true},
		{`{}`, dom.LateFee{}, false}, {`{"charged":true}`, dom.LateFee{}, false}, {`{"charged":false}`, dom.LateFee{}, false},
	} {
		answer = c.answer
		got, err := f.Late(context.Background(), "tenant", "inv")
		if got != c.want || (err == nil) != c.ok {
			t.Errorf("%s: %+v %v", c.answer, got, err)
		}
	}
	if want := `tenant /v1/fee-events {"fee_type":"LATE_PAYMENT","invoice_id":"inv","no_hold":true}`; strings.TrimSpace(body) != want {
		t.Errorf("sent %s", body)
	}
}
