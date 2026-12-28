package checks

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
)

func TestChecks(t *testing.T) {
	var answer, asked string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"t","expires_in":600}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		asked = r.Header.Get("X-Tenant-ID") + r.URL.Path + string(body)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := serviceclient.New(serviceclient.Config{BaseURL: srv.URL, TokenURL: srv.URL + "/token", ClientID: "c", ClientSecret: "s"}, nil)
	ctx := context.Background()

	answer = `{"open":true}`
	if yes, err := (Disputes{c}).Open(ctx, "ten", "inv"); err != nil || !yes || asked != `ten/v1/open-dispute-checks{"invoice_id":"inv"}` {
		t.Fatalf("%v %v, asked %s", yes, err, asked)
	}
	answer = `{"closed":false}`
	if yes, err := (Periods{c}).Closed(ctx, "ten", "2026-06"); err != nil || yes || asked != `ten/v1/closed-period-checks{"period":"2026-06"}` {
		t.Fatalf("%v %v, asked %s", yes, err, asked)
	}
	for _, answer = range []string{`{}`, `{"closed":null}`} {
		if _, err := (Periods{c}).Closed(ctx, "ten", "2026-06"); err == nil {
			t.Errorf("%s was taken for a no", answer)
		}
	}
	answer, status = `{"code":"FORBIDDEN"}`, http.StatusForbidden
	if _, err := (Periods{c}).Closed(ctx, "ten", "2026-06"); err == nil {
		t.Error("a refusal was taken for a no")
	}
}
