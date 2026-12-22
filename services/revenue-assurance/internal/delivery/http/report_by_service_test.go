package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Run results come only from a service account, and must name their evidence
// (backend #114). Both refusals happen before the usecase is reached, so a
// handler with no usecase is enough.
func TestRunResultsNeedAServiceAccountAndEvidence(t *testing.T) {
	h := &HTTPHandler{}
	for name, c := range map[string]struct {
		identity string
		body     string
		want     int
	}{
		"person's token":   {"Human", `{"records_checked":1,"evidence_id":"ev_1"}`, http.StatusForbidden},
		"no claims":        {"", `{"records_checked":1,"evidence_id":"ev_1"}`, http.StatusForbidden},
		"missing evidence": {"Machine", `{"records_checked":1}`, http.StatusBadRequest},
	} {
		for _, path := range []string{"/v1/reconciliation-runs/run_1/complete", "/v1/reconciliation-runs/run_1/partial"} {
			r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(c.body))
			r.SetPathValue("id", "run_1")
			if c.identity != "" {
				r = r.WithContext(context.WithValue(r.Context(), claimsCtxKey, &JWTClaims{IdentityType: c.identity}))
			}
			rec := httptest.NewRecorder()
			if strings.HasSuffix(path, "complete") {
				h.CompleteRun(rec, r)
			} else {
				h.PartialRun(rec, r)
			}
			if rec.Code != c.want {
				t.Errorf("%s %s: status %d, want %d (%s)", name, path, rec.Code, c.want, rec.Body.String())
			}
		}
	}
}
