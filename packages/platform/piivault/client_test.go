package piivault

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
)

func client(t *testing.T, status int, body string, check func(*http.Request)) *Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"t","expires_in":900}`))
			return
		}
		if r.Header.Get("X-Tenant-ID") != "tn" || r.Header.Get("Authorization") != "Bearer t" {
			t.Errorf("headers %v", r.Header)
		}
		if check != nil {
			check(r)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return New(serviceclient.Config{BaseURL: srv.URL, TokenURL: srv.URL + "/token", ClientID: "c", ClientSecret: "s"}, nil)
}

func TestClientSpeaksTheVaultsContract(t *testing.T) {
	ctx := context.Background()
	c := client(t, 201, `{"pii_token":"p1"}`, func(r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/pii/store" {
			t.Errorf("%s %s", r.Method, r.URL)
		}
	})
	if tok, err := c.Store(ctx, "tn", "b", "s", map[string]string{"email": "x"}); err != nil || tok != "p1" {
		t.Fatalf("%q %v", tok, err)
	}
	c = client(t, 200, `{"fields":{"email":"x@example.test"}}`, func(r *http.Request) {
		if r.URL.String() != "/v1/pii/p1?purpose=security_alert" {
			t.Errorf("%s", r.URL)
		}
	})
	if f, err := c.Read(ctx, "tn", "p1", PurposeSecurityAlert); err != nil || f["email"] != "x@example.test" {
		t.Fatalf("%v %v", f, err)
	}
	c = client(t, 200, `{"status":"SHREDDED"}`, func(r *http.Request) {
		if r.Method != "DELETE" || r.URL.Query().Get("reason") != "ERASURE_REQUEST" || r.URL.Query().Get("evidence_id") != "ev" {
			t.Errorf("%s %s", r.Method, r.URL)
		}
	})
	if err := c.Erase(ctx, "tn", "p1", "ev"); err != nil {
		t.Fatal(err)
	}
}

func TestClientErrors(t *testing.T) {
	ctx := context.Background()
	if _, err := client(t, 410, `{"code":"SHREDDED"}`, nil).Read(ctx, "tn", "p", "kyc"); !errors.Is(err, ErrErased) {
		t.Errorf("410: %v", err)
	}
	// Unknown to the vault: nothing held. A missing route is a failure.
	if err := client(t, 404, `{"code":"NOT_FOUND"}`, nil).Erase(ctx, "tn", "p", "ev"); err != nil {
		t.Errorf("unknown token: %v", err)
	}
	if err := client(t, 404, `404 page not found`, nil).Erase(ctx, "tn", "p", "ev"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("no such route: %v", err)
	}
	if err := client(t, 503, `{"code":"KEY_SERVICE_UNAVAILABLE"}`, nil).Erase(ctx, "tn", "p", "ev"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("503: %v", err)
	}
}
