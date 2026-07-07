package workflow

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/testsuite"
)

// stepCallOrder is shared across activity mocks in a test run to assert LIFO
// compensation ordering. Reset per subtest.
var stepCallOrder []string

func newSagaTestEnv(t *testing.T) (*testsuite.TestWorkflowEnvironment, *testsuite.WorkflowTestSuite) {
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()
	stepCallOrder = nil
	return env, suite
}

func input() OrderFulfilmentInput {
	return OrderFulfilmentInput{
		OrderID:             "ord_1",
		TenantID:            "tn_1",
		CorrelationID:       "cor_1",
		DataResidencyRegion: "us-east",
	}
}

func TestOrderFulfilmentSaga_HappyPath(t *testing.T) {
	env, _ := newSagaTestEnv(t)

	var a *Activities
	env.OnActivity(a.ValidateOrder, mock.Anything, mock.Anything).Return(nil).Once()
	env.OnActivity(a.ConfirmOrder, mock.Anything, mock.Anything).Return(nil).Once()
	env.OnActivity(a.StartProvisioning, mock.Anything, mock.Anything).Return(nil).Once()
	env.OnActivity(a.CompleteOrder, mock.Anything, mock.Anything).Return(nil).Once()

	env.ExecuteWorkflow(OrderFulfilmentSaga, input())

	if !env.IsWorkflowCompleted() {
		t.Fatalf("expected workflow to complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("expected no workflow error, got %v", err)
	}
	env.AssertExpectations(t)
}

func TestOrderFulfilmentSaga_FailsAtValidation_NoCompensationNeeded(t *testing.T) {
	env, _ := newSagaTestEnv(t)

	var a *Activities
	wantErr := errors.New("catalog unavailable")
	env.OnActivity(a.ValidateOrder, mock.Anything, mock.Anything).Return(wantErr).Once()

	env.ExecuteWorkflow(OrderFulfilmentSaga, input())

	if !env.IsWorkflowCompleted() {
		t.Fatalf("expected workflow to complete (with error)")
	}
	err := env.GetWorkflowError()
	if err == nil {
		t.Fatalf("expected workflow error, got nil")
	}
	// No compensation activities should have been invoked since nothing succeeded yet.
	env.AssertNotCalled(t, "CompensateValidateOrder", mock.Anything, mock.Anything)
	env.AssertNotCalled(t, "CompensateConfirmOrder", mock.Anything, mock.Anything)
	env.AssertNotCalled(t, "CompensateProvisioning", mock.Anything, mock.Anything)
}

func TestOrderFulfilmentSaga_FailsAtProvisioning_CompensatesPriorStepsInLIFOOrder(t *testing.T) {
	env, _ := newSagaTestEnv(t)

	var a *Activities
	env.OnActivity(a.ValidateOrder, mock.Anything, mock.Anything).
		Return(nil).Once()
	env.OnActivity(a.ConfirmOrder, mock.Anything, mock.Anything).
		Return(nil).Once()
	env.OnActivity(a.StartProvisioning, mock.Anything, mock.Anything).
		Return(errors.New("network gateway timeout")).Once()

	env.OnActivity(a.CompensateConfirmOrder, mock.Anything, mock.Anything).
		Run(func(args mock.Arguments) { stepCallOrder = append(stepCallOrder, "CompensateConfirmOrder") }).
		Return(nil).Once()
	env.OnActivity(a.CompensateValidateOrder, mock.Anything, mock.Anything).
		Run(func(args mock.Arguments) { stepCallOrder = append(stepCallOrder, "CompensateValidateOrder") }).
		Return(nil).Once()

	env.ExecuteWorkflow(OrderFulfilmentSaga, input())

	if !env.IsWorkflowCompleted() {
		t.Fatalf("expected workflow to complete (with error)")
	}
	if err := env.GetWorkflowError(); err == nil {
		t.Fatalf("expected workflow error from failed provisioning step")
	}

	// CompleteOrder must never run since StartProvisioning failed.
	env.AssertNotCalled(t, "CompleteOrder", mock.Anything, mock.Anything)
	// Provisioning was never confirmed as started, so its own compensation must not run.
	env.AssertNotCalled(t, "CompensateProvisioning", mock.Anything, mock.Anything)

	env.AssertExpectations(t)

	if len(stepCallOrder) != 2 {
		t.Fatalf("expected exactly 2 compensations to run, got %v", stepCallOrder)
	}
	// LIFO: ConfirmOrder was registered after ValidateOrder, so its compensation runs first.
	if stepCallOrder[0] != "CompensateConfirmOrder" || stepCallOrder[1] != "CompensateValidateOrder" {
		t.Fatalf("expected compensations in LIFO order [CompensateConfirmOrder, CompensateValidateOrder], got %v", stepCallOrder)
	}
}

func TestOrderFulfilmentSaga_FailsAtCompleteOrder_CompensatesAllThreePriorSteps(t *testing.T) {
	env, _ := newSagaTestEnv(t)

	var a *Activities
	env.OnActivity(a.ValidateOrder, mock.Anything, mock.Anything).Return(nil).Once()
	env.OnActivity(a.ConfirmOrder, mock.Anything, mock.Anything).Return(nil).Once()
	env.OnActivity(a.StartProvisioning, mock.Anything, mock.Anything).Return(nil).Once()
	env.OnActivity(a.CompleteOrder, mock.Anything, mock.Anything).Return(errors.New("activation rejected")).Once()

	env.OnActivity(a.CompensateProvisioning, mock.Anything, mock.Anything).
		Run(func(args mock.Arguments) { stepCallOrder = append(stepCallOrder, "CompensateProvisioning") }).
		Return(nil).Once()
	env.OnActivity(a.CompensateConfirmOrder, mock.Anything, mock.Anything).
		Run(func(args mock.Arguments) { stepCallOrder = append(stepCallOrder, "CompensateConfirmOrder") }).
		Return(nil).Once()
	env.OnActivity(a.CompensateValidateOrder, mock.Anything, mock.Anything).
		Run(func(args mock.Arguments) { stepCallOrder = append(stepCallOrder, "CompensateValidateOrder") }).
		Return(nil).Once()

	env.ExecuteWorkflow(OrderFulfilmentSaga, input())

	if err := env.GetWorkflowError(); err == nil {
		t.Fatalf("expected workflow error from failed CompleteOrder step")
	}
	env.AssertExpectations(t)

	want := []string{"CompensateProvisioning", "CompensateConfirmOrder", "CompensateValidateOrder"}
	if len(stepCallOrder) != len(want) {
		t.Fatalf("expected %d compensations, got %v", len(want), stepCallOrder)
	}
	for i, name := range want {
		if stepCallOrder[i] != name {
			t.Fatalf("expected compensation order %v, got %v", want, stepCallOrder)
		}
	}
}

func TestOrderFulfilmentSaga_CompensationFailureDoesNotStopOtherRollbacks(t *testing.T) {
	env, _ := newSagaTestEnv(t)

	var a *Activities
	env.OnActivity(a.ValidateOrder, mock.Anything, mock.Anything).Return(nil).Once()
	env.OnActivity(a.ConfirmOrder, mock.Anything, mock.Anything).Return(nil).Once()
	env.OnActivity(a.StartProvisioning, mock.Anything, mock.Anything).Return(errors.New("gateway timeout")).Once()

	// The first compensation to run (ConfirmOrder's) fails on every retry attempt
	// (the activity options' RetryPolicy allows up to 5 attempts), but ValidateOrder's
	// compensation must still be attempted afterwards (the saga's disconnected-context
	// defer does not short-circuit the remaining compensations on a compensation error).
	env.OnActivity(a.CompensateConfirmOrder, mock.Anything, mock.Anything).
		Run(func(args mock.Arguments) { stepCallOrder = append(stepCallOrder, "CompensateConfirmOrder") }).
		Return(errors.New("refund service unavailable"))
	env.OnActivity(a.CompensateValidateOrder, mock.Anything, mock.Anything).
		Run(func(args mock.Arguments) { stepCallOrder = append(stepCallOrder, "CompensateValidateOrder") }).
		Return(nil).Once()

	env.ExecuteWorkflow(OrderFulfilmentSaga, input())

	if err := env.GetWorkflowError(); err == nil {
		t.Fatalf("expected workflow error from failed provisioning step")
	}
	env.AssertExpectations(t)

	if len(stepCallOrder) == 0 || stepCallOrder[len(stepCallOrder)-1] != "CompensateValidateOrder" {
		t.Fatalf("expected CompensateValidateOrder to run despite CompensateConfirmOrder failing on every retry, got %v", stepCallOrder)
	}
}
