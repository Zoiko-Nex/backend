package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	onboardingUC "zoikonex/integration-ecosystem/internal/usecase/onboarding"
)

// An unexpected failure is the server's fault: it must not reach the operator
// as a "validation error" carrying the database's own words (found end to end:
// a SQLSTATE message shown as a toast).
func TestOnboardingErrorsDoNotLeakInternals(t *testing.T) {
	h := &HTTPHandler{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	cases := []struct {
		err    error
		status int
		code   string
		leak   string
	}{
		{errors.New("ERROR: inconsistent types deduced for parameter $1 (SQLSTATE 42P08)"), http.StatusInternalServerError, "INTERNAL_ERROR", "SQLSTATE"},
		{fmt.Errorf("%w: login_url must be https", onboardingUC.ErrInvalidCredentialMaterial), http.StatusUnprocessableEntity, "VALIDATION_ERROR", ""},
		{onboardingUC.ErrInvalidDecision, http.StatusBadRequest, "VALIDATION_ERROR", ""},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		h.writeOnboardingError(rec, httptest.NewRequest(http.MethodPost, "/v1/connectors/x/credentials", nil), "SubmitCredential", tc.err)
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != tc.status || body["code"] != tc.code {
			t.Errorf("%v: got %d %v, want %d %s", tc.err, rec.Code, body["code"], tc.status, tc.code)
		}
		if tc.leak != "" && strings.Contains(rec.Body.String(), tc.leak) {
			t.Errorf("internal detail leaked: %s", rec.Body.String())
		}
	}
}
