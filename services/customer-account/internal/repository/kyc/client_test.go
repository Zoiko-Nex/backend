package kyc

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
)

func TestLatestCase(t *testing.T) {
	var gotAuth, gotPath string
	status, body := http.StatusOK, `{"case_id":"k1","status":"APPROVED","expires_at":"2030-01-01T00:00:00Z"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c := NewClient(srv.URL + "/")
	ctx := contextkeys.WithBearerToken(context.Background(), "caller-token")

	got, err := c.LatestCase(ctx, "cust_1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotAuth != "Bearer caller-token" {
		t.Fatalf("caller token not relayed, got %q", gotAuth)
	}
	if gotPath != "/v1/kyc/customers/cust_1/case" {
		t.Fatalf("wrong path %q", gotPath)
	}
	if got.CaseID != "k1" || got.Status != "APPROVED" || got.ExpiresAt == nil {
		t.Fatalf("unexpected case %+v", got)
	}

	status, body = http.StatusNotFound, `{"code":"NOT_FOUND"}`
	if _, err := c.LatestCase(ctx, "cust_1"); !errors.Is(err, ErrNoCase) {
		t.Fatalf("404 should be ErrNoCase, got %v", err)
	}

	status, body = http.StatusForbidden, `{}`
	if _, err := c.LatestCase(ctx, "cust_1"); err == nil || errors.Is(err, ErrNoCase) {
		t.Fatalf("403 must be an error and not 'no case', got %v", err)
	}

	if _, err := c.LatestCase(context.Background(), "cust_1"); err == nil {
		t.Fatalf("without a caller token the check must not be attempted")
	}
}
