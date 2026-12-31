package bills

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"

	"zoikonex/customer-account/internal/domain/message"
)

func TestPDF(t *testing.T) {
	var status int
	var answer, asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"t","expires_in":600}`))
			return
		}
		asked = r.Method + " " + r.Header.Get("X-Tenant-ID") + r.URL.Path
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := Client{serviceclient.New(serviceclient.Config{BaseURL: srv.URL, TokenURL: srv.URL + "/token", ClientID: "c", ClientSecret: "s"}, nil)}
	for name, x := range map[string]struct {
		status   int
		answer   string
		ok, gone bool
	}{
		"a bill":       {200, "%PDF-1.3", true, false},
		"cancelled":    {404, `{"code":"NOT_FOUND"}`, false, true},
		"no route":     {404, "404 page not found", false, false},
		"not allowed":  {403, `{"code":"FORBIDDEN"}`, false, false},
		"not a PDF":    {200, "<html>", false, false},
		"billing down": {502, "", false, false},
	} {
		status, answer = x.status, x.answer
		pdf, err := c.PDF(context.Background(), "ten", "b")
		if (err == nil) != x.ok || errors.Is(err, message.ErrNotFound) != x.gone || (x.ok && string(pdf) != x.answer) {
			t.Errorf("%s: %q, %v", name, pdf, err)
		}
	}
	if asked != "GET ten/v1/issued-bills/b/pdf" {
		t.Errorf("asked %s", asked)
	}
	status, answer = 200, "%PDF-1.3"
	if _, err := c.CreditNotePDF(context.Background(), "ten", "b", "n"); err != nil || asked != "GET ten/v1/issued-bills/b/credit-notes/n/pdf" {
		t.Errorf("asked %s, %v", asked, err)
	}
}
