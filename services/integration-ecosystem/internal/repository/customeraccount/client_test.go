package customeraccount

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	domcb "zoikonex/integration-ecosystem/internal/domain/callback"
	linealertUC "zoikonex/integration-ecosystem/internal/usecase/linealert"
)

type fakeServices struct {
	tokens    atomic.Int32
	asks      atomic.Int32
	rejectFor int32 // answer 401 to this many asks first
	answer    int
	code      string
	lastBody  map[string]string
	lastAuth  string
	tenant    string
	path      string // of the last line check
}

func (f *fakeServices) server(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth/v1/token", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("grant_type") != "client_credentials" || r.FormValue("client_id") != "svc" || r.FormValue("client_secret") != "s3cret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		n := f.tokens.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok" + string(rune('0'+n)), "expires_in": 900})
	})
	mux.HandleFunc("POST /v1/port-out-validations", func(w http.ResponseWriter, r *http.Request) {
		n := f.asks.Add(1)
		f.lastAuth, f.tenant = r.Header.Get("Authorization"), r.Header.Get("X-Tenant-ID")
		_ = json.NewDecoder(r.Body).Decode(&f.lastBody)
		if n <= f.rejectFor {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(f.answer)
		_ = json.NewEncoder(w).Encode(map[string]string{"code": f.code})
	})
	lineCheck := func(w http.ResponseWriter, r *http.Request) {
		f.asks.Add(1)
		f.path = r.URL.Path
		f.lastAuth, f.tenant = r.Header.Get("Authorization"), r.Header.Get("X-Tenant-ID")
		_ = json.NewDecoder(r.Body).Decode(&f.lastBody)
		w.WriteHeader(f.answer)
		_ = json.NewEncoder(w).Encode(map[string]string{"code": f.code, "reason": "SIM_CHANGE_LOCKED"})
	}
	mux.HandleFunc("POST /v1/sim-change-checks", lineCheck)
	mux.HandleFunc("POST /v1/line-cancellation-checks", lineCheck)
	mux.HandleFunc("POST /v1/line-cancellation-checks/{id}/confirm", lineCheck)
	mux.HandleFunc("POST /v1/line-alert-contact-lookups", func(w http.ResponseWriter, r *http.Request) {
		f.asks.Add(1)
		f.lastAuth, f.tenant = r.Header.Get("Authorization"), r.Header.Get("X-Tenant-ID")
		_ = json.NewDecoder(r.Body).Decode(&f.lastBody)
		w.WriteHeader(f.answer)
		if f.answer == http.StatusOK {
			_ = json.NewEncoder(w).Encode(map[string]string{"email": "owner@example.com"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"code": f.code})
	})
	mux.HandleFunc("POST /v1/line-alert-hold-checks", func(w http.ResponseWriter, r *http.Request) {
		f.lastAuth, f.tenant = r.Header.Get("Authorization"), r.Header.Get("X-Tenant-ID")
		_ = json.NewDecoder(r.Body).Decode(&f.lastBody)
		w.WriteHeader(f.answer)
		_, _ = w.Write([]byte(f.code)) // the raw answer body
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func validator(s *httptest.Server) *Client {
	return New(Config{BaseURL: s.URL + "/", TokenURL: s.URL + "/oauth/v1/token", ClientID: "svc", ClientSecret: "s3cret"}, s.Client())
}

var req = domcb.PortOutRequest{TenantID: "t-1", ConnectorID: "c-1", MSISDN: "6465550100",
	AccountNumber: "ZM-1", Password: "482913", ZIP: "10001", Name: "A B"}

func TestUnitValidatorRelaysTheQuestionAndTheCode(t *testing.T) {
	f := &fakeServices{answer: http.StatusOK, code: "7A"}
	v := validator(f.server(t))
	code, err := v.ValidatePortOut(context.Background(), req)
	if err != nil || code != "7A" {
		t.Fatalf("got %q, %v", code, err)
	}
	if f.tenant != "t-1" || f.lastAuth != "Bearer tok1" {
		t.Fatalf("tenant %q auth %q", f.tenant, f.lastAuth)
	}
	want := map[string]string{"connector_id": "c-1", "msisdn": "6465550100", "account_number": "ZM-1", "pin": "482913", "zip": "10001", "name": "A B"}
	for k, w := range want {
		if f.lastBody[k] != w {
			t.Fatalf("%s: got %q", k, f.lastBody[k])
		}
	}
	// The token is reused while valid.
	_, _ = v.ValidatePortOut(context.Background(), req)
	if f.tokens.Load() != 1 {
		t.Fatalf("tokens fetched %d", f.tokens.Load())
	}
}

func TestUnitValidatorRenewsARejectedTokenOnce(t *testing.T) {
	f := &fakeServices{answer: http.StatusOK, code: "8C", rejectFor: 1}
	code, err := validator(f.server(t)).ValidatePortOut(context.Background(), req)
	if err != nil || code != "8C" || f.tokens.Load() != 2 {
		t.Fatalf("got %q, %v, tokens %d", code, err, f.tokens.Load())
	}
}

func TestUnitValidatorFailuresAreErrorsNeverCodes(t *testing.T) {
	for name, f := range map[string]*fakeServices{
		"server error":              {answer: http.StatusInternalServerError, code: "7A"},
		"forbidden":                 {answer: http.StatusForbidden, code: "7A"},
		"no code":                   {answer: http.StatusOK, code: ""},
		"token keeps being refused": {answer: http.StatusOK, code: "7A", rejectFor: 5},
	} {
		t.Run(name, func(t *testing.T) {
			if code, err := validator(f.server(t)).ValidatePortOut(context.Background(), req); err == nil {
				t.Fatalf("got code %q without error", code)
			}
		})
	}
	bad := &fakeServices{answer: http.StatusOK, code: "7A"}
	s := bad.server(t)
	v := New(Config{BaseURL: s.URL, TokenURL: s.URL + "/oauth/v1/token", ClientID: "svc", ClientSecret: "wrong"}, s.Client())
	if _, err := v.ValidatePortOut(context.Background(), req); err == nil || bad.asks.Load() != 0 {
		t.Fatal("asked customer-account without a token")
	}
}

func TestUnitConfigComplete(t *testing.T) {
	if (Config{BaseURL: "x", TokenURL: "y", ClientID: "z"}).Complete() {
		t.Fatal("missing secret must be incomplete")
	}
	if !(Config{BaseURL: "x", TokenURL: "y", ClientID: "z", ClientSecret: "s"}).Complete() {
		t.Fatal("complete config")
	}
}

func TestUnitSIMChangeCheckOnlyAnExplicitAllowAllows(t *testing.T) {
	cases := map[string]struct {
		answer  int
		code    string
		allowed bool
		err     bool
	}{
		"allowed":           {http.StatusOK, "ALLOWED", true, false},
		"denied":            {http.StatusOK, "DENIED", false, false},
		"unexpected answer": {http.StatusOK, "MAYBE", false, true},
		"server error":      {http.StatusInternalServerError, "ALLOWED", false, true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := &fakeServices{answer: c.answer, code: c.code}
			got, err := validator(f.server(t)).CheckSIMChange(context.Background(), "t-1", "c-1", "6465550100")
			if (err != nil) != c.err || got.Allowed != c.allowed {
				t.Fatalf("got %+v, %v", got, err)
			}
			if !c.err && (f.tenant != "t-1" || f.lastBody["msisdn"] != "6465550100" || f.lastBody["connector_id"] != "c-1") {
				t.Fatalf("tenant %q body %v", f.tenant, f.lastBody)
			}
		})
	}
}

// D08 A3.3: the lookup sends the number in the body; NO_ALERT_CONTACT means no
// email, but any other 404 (an older customer-account) is an error.
func TestUnitAlertEmailLookup(t *testing.T) {
	f := &fakeServices{answer: http.StatusOK}
	c := validator(f.server(t))
	email, err := c.AlertEmail(context.Background(), "t-1", "6465550100")
	if err != nil || email != "owner@example.com" || f.lastBody["msisdn"] != "6465550100" || f.tenant != "t-1" {
		t.Fatalf("email %q err %v body %v tenant %q", email, err, f.lastBody, f.tenant)
	}
	f.answer, f.code = http.StatusNotFound, "NO_ALERT_CONTACT"
	if _, err := c.AlertEmail(context.Background(), "t-1", "6465550100"); !errors.Is(err, linealertUC.ErrNoContact) {
		t.Fatalf("no contact: err = %v", err)
	}
	f.code = "NOT_FOUND"
	if _, err := c.AlertEmail(context.Background(), "t-1", "6465550100"); err == nil || errors.Is(err, linealertUC.ErrNoContact) {
		t.Fatalf("route missing must be an error, got %v", err)
	}
}

// Safe Connections: an answer without the withhold field is an error, never
// "no hold".
func TestUnitAlertHoldCheck(t *testing.T) {
	f := &fakeServices{answer: http.StatusOK, code: `{"withhold":true}`}
	c := validator(f.server(t))
	if held, err := c.AlertWithheld(context.Background(), "t-1", "6465550100"); err != nil || !held || f.lastBody["msisdn"] != "6465550100" {
		t.Fatalf("held %v err %v body %v", held, err, f.lastBody)
	}
	f.code = `{"withhold":false}`
	if held, err := c.AlertWithheld(context.Background(), "t-1", "6465550100"); err != nil || held {
		t.Fatalf("not held: %v %v", held, err)
	}
	f.code = `{}`
	if _, err := c.AlertWithheld(context.Background(), "t-1", "6465550100"); err == nil {
		t.Fatal("an answer without withhold was taken as no hold")
	}
	f.answer, f.code = http.StatusNotFound, `{"code":"NOT_FOUND"}`
	if _, err := c.AlertWithheld(context.Background(), "t-1", "6465550100"); err == nil {
		t.Fatal("a missing route was taken as no hold")
	}
}

func TestUnitCancellationCheckAndRecheckRoutes(t *testing.T) {
	for code, allowed := range map[string]bool{"ALLOWED": true, "DENIED": false} {
		f := &fakeServices{answer: http.StatusOK, code: code}
		v := validator(f.server(t))
		got, err := v.CheckCancellation(context.Background(), "t-1", "c-1", "6465550100")
		if err != nil || got.Allowed != allowed || f.path != "/v1/line-cancellation-checks" || f.lastBody["msisdn"] != "6465550100" || f.tenant != "t-1" {
			t.Fatalf("check: %+v, %v, %s %v", got, err, f.path, f.lastBody)
		}
		got, err = v.ConfirmCancellation(context.Background(), "t-1", "r-1")
		if err != nil || got.Allowed != allowed || f.path != "/v1/line-cancellation-checks/r-1/confirm" {
			t.Fatalf("confirm: %+v, %v, %s", got, err, f.path)
		}
	}
	f := &fakeServices{answer: http.StatusNotFound, code: "ALLOWED"}
	if got, err := validator(f.server(t)).CheckCancellation(context.Background(), "t-1", "c-1", "6465550100"); err == nil || got.Allowed {
		t.Fatalf("an older customer-account without the route: %+v, %v", got, err)
	}
}
