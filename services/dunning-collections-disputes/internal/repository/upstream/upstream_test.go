package upstream

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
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
