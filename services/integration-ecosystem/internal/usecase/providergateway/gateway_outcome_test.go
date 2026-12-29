package providergateway

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
	"testing"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
)

// What the gateway tells a caller when no answer came back decides whether
// the caller repeats a write. A write that may have reached the provider is
// OUTCOME_UNKNOWN and not retryable; PROVIDER_UNAVAILABLE (retryable) is kept
// for failures known to have sent nothing.

func dispatchWith(t *testing.T, res *invocationUC.Result, invokeErr error) error {
	t.Helper()
	gw, _, _ := newHarness(t, []connector.Connector{stripeConnector("conn-a")}, res, invokeErr)
	_, err := gw.Authorize(tenantCtx(), authorizeRequest())
	return err
}

func assertUnknownNotRetryable(t *testing.T, err error) {
	t.Helper()
	canonical := assertCode(t, err, pc.ErrCodeOutcomeUnknown)
	if canonical.Retryable {
		t.Error("OUTCOME_UNKNOWN must not be retryable")
	}
	if strings.Contains(canonical.Message, "not attempted") {
		t.Errorf("message %q says the call was not attempted; it may have reached the provider", canonical.Message)
	}
}

func timedOut() error {
	return fmt.Errorf("provider op failed after 1 attempt(s): %w", context.DeadlineExceeded)
}

func TestATimeoutAfterDispatchIsAnUnknownOutcome(t *testing.T) {
	res := &invocationUC.Result{InvocationID: "inv_t", Attempts: 1, Outcome: invocation.OutcomeOutcomeUnknown}
	assertUnknownNotRetryable(t, dispatchWith(t, res, timedOut()))
}

// A replay carries the recorded outcome and only the text of the recorded
// error, so the outcome alone must decide.
func TestAReplayedTimeoutIsAnUnknownOutcome(t *testing.T) {
	res := &invocationUC.Result{InvocationID: "inv_t", Attempts: 1, Outcome: invocation.OutcomeOutcomeUnknown, Replayed: true}
	assertUnknownNotRetryable(t, dispatchWith(t, res, errors.New(timedOut().Error())))
}

func TestAStaleOrInProgressClaimIsAnUnknownOutcome(t *testing.T) {
	for name, err := range map[string]error{
		"stale":               invocationUC.ErrIdempotencyOutcomeUnknown,
		"in progress":         invocationUC.ErrIdempotencyInProgress,
		"stale, wrapped":      fmt.Errorf("claim: %w", invocationUC.ErrIdempotencyOutcomeUnknown),
		"in progress wrapped": fmt.Errorf("claim: %w", invocationUC.ErrIdempotencyInProgress),
	} {
		t.Run(name, func(t *testing.T) {
			assertUnknownNotRetryable(t, dispatchWith(t, nil, err))
		})
	}
}

// Any other failure with no result is still before dispatch: the key store
// failing to claim, for one.
func TestAFailureBeforeAnyResultIsStillNotAttempted(t *testing.T) {
	canonical := assertCode(t, dispatchWith(t, nil, errors.New("claim the idempotency key: store unavailable")), pc.ErrCodeProviderUnavailable)
	if !canonical.Retryable || !strings.Contains(canonical.Message, "not attempted") {
		t.Errorf("error = %+v, want retryable and not attempted", canonical)
	}
}

func TestARefusedConnectionStaysProviderUnavailable(t *testing.T) {
	refused := fmt.Errorf("provider op failed after 1 attempt(s): %w",
		&net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED})
	res := &invocationUC.Result{InvocationID: "inv_d", Attempts: 1, Outcome: invocation.OutcomeTransportError}
	canonical := assertCode(t, dispatchWith(t, res, refused), pc.ErrCodeProviderUnavailable)
	if !canonical.Retryable {
		t.Error("a refused connection sent nothing and must stay retryable")
	}
}

func TestACircuitBreakerRefusalIsUnchanged(t *testing.T) {
	res := &invocationUC.Result{InvocationID: "inv_b", Outcome: invocation.OutcomeRejected}
	canonical := assertCode(t, dispatchWith(t, res, invocationUC.ErrProviderSuspended), pc.ErrCodeProviderUnavailable)
	if !canonical.Retryable || !strings.Contains(canonical.Message, "nothing was sent") {
		t.Errorf("breaker refusal = %+v, want retryable and nothing sent", canonical)
	}
}

// A provider without an interpreter records a timeout as TIMEOUT, never
// OUTCOME_UNKNOWN; Stripe's answer is unchanged.
func TestAnUninterpretedTimeoutIsUnchanged(t *testing.T) {
	res := &invocationUC.Result{InvocationID: "inv_s", Attempts: 1, Outcome: invocation.OutcomeTimeout}
	canonical := assertCode(t, dispatchWith(t, res, timedOut()), pc.ErrCodeProviderUnavailable)
	if !canonical.Retryable {
		t.Error("an uninterpreted timeout stays retryable")
	}
}

// The answer began (a 2xx or 5xx status) and then the connection failed: the
// write may have taken effect, whatever part of the body arrived.
func TestACutAnswerToAWriteIsAnUnknownOutcome(t *testing.T) {
	for _, status := range []int{0, 200, 201, 302, 500, 503} {
		for _, body := range []string{"", `{"id":"pi_`} {
			t.Run(fmt.Sprintf("%d/%q", status, body), func(t *testing.T) {
				res := &invocationUC.Result{InvocationID: "inv_c", Attempts: 1, Status: status,
					Body: []byte(body), Outcome: invocation.OutcomeOutcomeUnknown}
				assertUnknownNotRetryable(t, dispatchWith(t, res, errors.New("unexpected EOF")))
			})
		}
	}
}
