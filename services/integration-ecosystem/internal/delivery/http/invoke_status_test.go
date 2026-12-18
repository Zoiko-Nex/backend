package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	dominv "zoikonex/integration-ecosystem/internal/domain/invocation"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
)

// Nexus answers a refused activation with HTTP 200. Our own status must not
// repeat that 200 to the console.
func TestInvokeStatusCodeFollowsTheOutcome(t *testing.T) {
	cases := []struct {
		outcome string
		status  int
		want    int
	}{
		{dominv.OutcomeSuccess, 200, http.StatusOK},
		{dominv.OutcomePending, 200, http.StatusAccepted},
		{dominv.OutcomeProviderRejected, 200, http.StatusUnprocessableEntity},
		{dominv.OutcomeOutcomeUnknown, 200, http.StatusBadGateway},
		{dominv.OutcomeProviderError, 503, http.StatusBadGateway},
		{dominv.OutcomeTimeout, 0, http.StatusBadGateway},
	}
	for _, tc := range cases {
		got := invokeStatusCode(&invocationUC.Result{Outcome: tc.outcome, Status: tc.status})
		if got != tc.want {
			t.Errorf("%s (provider %d): got %d, want %d", tc.outcome, tc.status, got, tc.want)
		}
	}
}

func TestInvokeStatusCodeTellsCallersToBackOff(t *testing.T) {
	quota := &invocationUC.Result{Outcome: dominv.OutcomeProviderRejected, OutcomeClass: "RATE_LIMITED", Status: 200}
	if got := invokeStatusCode(quota); got != http.StatusTooManyRequests {
		t.Errorf("provider quota: got %d, want 429", got)
	}
	busy := &invocationUC.Result{Outcome: dominv.OutcomeProviderRejected, OutcomeClass: "IN_PROGRESS_CONFLICT", Status: 200}
	if got := invokeStatusCode(busy); got != http.StatusConflict {
		t.Errorf("subscriber busy: got %d, want 409", got)
	}
}

func decodeInvokeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %s", rec.Body.String())
	}
	return body
}

// A write whose answer was lost has a ledger row; the operator must see it, and
// that it may already have been applied, not a bare "provider unreachable".
func TestInvokeErrorWithALedgerRowCarriesTheInvocation(t *testing.T) {
	h := &HTTPHandler{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	cases := []struct {
		name       string
		result     *invocationUC.Result
		err        error
		wantStatus int
		wantCode   string
	}{
		{"unknown outcome after a transport failure",
			&invocationUC.Result{InvocationID: "inv-1", Provider: "nexus", Outcome: dominv.OutcomeOutcomeUnknown, Attempts: 1},
			errors.New("read tcp: connection reset"), http.StatusBadGateway, "PROVIDER_UNREACHABLE"},
		{"timeout",
			&invocationUC.Result{InvocationID: "inv-2", Provider: "nexus", Outcome: dominv.OutcomeTimeout, Attempts: 2},
			errors.New("context deadline exceeded"), http.StatusBadGateway, "PROVIDER_UNREACHABLE"},
		{"refused by our own limiter",
			&invocationUC.Result{InvocationID: "inv-3", Provider: "nexus", Outcome: "RATE_LIMITED", Attempts: 0},
			fmt.Errorf("bulk-requests: %w", invocationUC.ErrRateLimited), http.StatusTooManyRequests, "RATE_LIMITED"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.writeInvokeError(rec, httptest.NewRequest(http.MethodPost, "/v1/connectors/c/invoke", nil), tc.result, tc.err)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status %d, want %d", rec.Code, tc.wantStatus)
			}
			body := decodeInvokeBody(t, rec)
			if body["invocation_id"] != tc.result.InvocationID || body["outcome"] != tc.result.Outcome || body["provider"] != "nexus" {
				t.Errorf("invocation fields missing: %v", body)
			}
			if body["code"] != tc.wantCode || body["message"] == nil || body["details"] == nil {
				t.Errorf("error envelope missing: %v", body)
			}
		})
	}

	// Refused before anything was written: no ledger row, a plain envelope.
	rec := httptest.NewRecorder()
	h.writeInvokeError(rec, httptest.NewRequest(http.MethodPost, "/v1/connectors/c/invoke", nil), nil, invocationUC.ErrConnectorNotFound)
	if body := decodeInvokeBody(t, rec); body["invocation_id"] != nil || rec.Code != http.StatusNotFound {
		t.Errorf("not-found refusal: %d %v", rec.Code, body)
	}
}

func TestInvokeBodyMarksUATCalls(t *testing.T) {
	if got := invocationBody(&invocationUC.Result{InvocationID: "i", UAT: true})["uat"]; got != true {
		t.Errorf("uat = %v, want true", got)
	}
	if _, present := invocationBody(&invocationUC.Result{InvocationID: "i"})["uat"]; present {
		t.Error("uat present on a live call")
	}
}

func TestInvokeKeyConflictsAreTheirOwnErrors(t *testing.T) {
	h := &HTTPHandler{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for err, want := range map[error]struct {
		status int
		code   string
	}{
		invocationUC.ErrIdempotencyKeyReused:  {http.StatusUnprocessableEntity, "IDEMPOTENCY_KEY_REUSED"},
		invocationUC.ErrIdempotencyInProgress: {http.StatusConflict, "IDEMPOTENCY_IN_PROGRESS"},
		// Not a retry invitation: the first request may have reached the provider.
		invocationUC.ErrIdempotencyOutcomeUnknown: {http.StatusConflict, "IDEMPOTENCY_OUTCOME_UNKNOWN"},
		// Not a 502: nothing was sent, so a later retry is safe.
		invocationUC.ErrProviderSuspended: {http.StatusServiceUnavailable, "PROVIDER_SUSPENDED"},
	} {
		rec := httptest.NewRecorder()
		h.writeInvokeError(rec, httptest.NewRequest(http.MethodPost, "/v1/connectors/c/invoke", nil), nil, err)
		if body := decodeInvokeBody(t, rec); rec.Code != want.status || body["code"] != want.code {
			t.Errorf("%v: %d %v", err, rec.Code, body)
		}
	}
}
