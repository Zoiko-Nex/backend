package http

import (
	"net/http"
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
