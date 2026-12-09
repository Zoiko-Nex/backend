package http

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
)

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestCorrelationIDGeneratedAndBoundToContext(t *testing.T) {
	var inCtx string
	h := CorrelationIDMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inCtx = GetCorrelationID(r.Context())
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/usage/rated", nil))

	hdr := rec.Header().Get("X-Correlation-Id")
	if !uuidRe.MatchString(hdr) {
		t.Fatalf("generated correlation id %q is not a v4 UUID", hdr)
	}
	if inCtx != hdr {
		t.Fatalf("context correlation id %q != response header %q", inCtx, hdr)
	}
}

func TestCorrelationIDFromCallerIsKept(t *testing.T) {
	h := CorrelationIDMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Correlation-Id", "cor-abc")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if got := rec.Header().Get("X-Correlation-Id"); got != "cor-abc" {
		t.Fatalf("header = %q, want caller's cor-abc", got)
	}
}
