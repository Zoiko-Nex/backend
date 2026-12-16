package oauth2cc

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// A server that, like Transatel, compares Basic credentials exactly as typed
// and does not undo the RFC 6749 form encoding.
func asTypedOnly(id, secret string) func(w http.ResponseWriter, r *http.Request, n int32) {
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(id+":"+secret))
	return func(w http.ResponseWriter, r *http.Request, _ int32) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != want {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"invalid_client"}`)
			return
		}
		_, _ = io.WriteString(w, `{"access_token":"tok-typed","token_type":"Bearer","expires_in":3600}`)
	}
}

// A secret with ! and % is refused in RFC form by such a server, then accepted
// exactly as typed: one retry, one token.
func TestCredentialWithSymbolsIsRetriedAsTyped(t *testing.T) {
	f := newFixture(t, Options{})
	f.resolver.cred.ClientID = "zoiko.uk"
	f.resolver.cred.ClientSecret = "s3cr!t%42"
	f.srv.respond = asTypedOnly("zoiko.uk", "s3cr!t%42")
	tok, err := f.p.Token(context.Background(), f.request(tenantA, connX, "PRODUCTION"))
	if err != nil || tok != "tok-typed" {
		t.Fatalf("token %q err %v", tok, err)
	}
	if n := f.srv.hits.Load(); n != 2 {
		t.Fatalf("%d token requests, want 2 (RFC form, then as typed)", n)
	}
	if strings.Contains(f.logs.String(), "s3cr!t%42") {
		t.Fatal("the secret reached the logs")
	}
}

// A credential the encoding leaves unchanged is never sent twice: a wrong one
// stays a single refusal.
func TestPlainCredentialIsNotRetried(t *testing.T) {
	f := newFixture(t, Options{})
	f.srv.respond = func(w http.ResponseWriter, _ *http.Request, _ int32) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"invalid_client"}`)
	}
	_, err := f.p.Token(context.Background(), f.request(tenantA, connX, "PRODUCTION"))
	if !errors.Is(err, ErrTokenRejected) || f.srv.hits.Load() != 1 {
		t.Fatalf("err %v after %d requests, want one refusal", err, f.srv.hits.Load())
	}
}

// Only invalid_client triggers the retry; another refusal is final.
func TestOtherRefusalsAreNotRetried(t *testing.T) {
	f := newFixture(t, Options{})
	f.resolver.cred.ClientSecret = "s3cr!t"
	f.srv.respond = func(w http.ResponseWriter, _ *http.Request, _ int32) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":"invalid_scope"}`)
	}
	_, err := f.p.Token(context.Background(), f.request(tenantA, connX, "PRODUCTION"))
	if !errors.Is(err, ErrTokenRejected) || f.srv.hits.Load() != 1 {
		t.Fatalf("err %v after %d requests", err, f.srv.hits.Load())
	}
}
