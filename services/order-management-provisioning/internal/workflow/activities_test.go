package workflow

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
)

type namedActivity struct {
	name string
	run  func(context.Context, OrderFulfilmentInput) error
}

func allActivities() []namedActivity {
	a := &Activities{}
	return []namedActivity{
		{"ValidateOrder", a.ValidateOrder},
		{"ConfirmOrder", a.ConfirmOrder},
		{"StartProvisioning", a.StartProvisioning},
		{"CompleteOrder", a.CompleteOrder},
		{"CompensateValidateOrder", a.CompensateValidateOrder},
		{"CompensateConfirmOrder", a.CompensateConfirmOrder},
		{"CompensateProvisioning", a.CompensateProvisioning},
	}
}

// Issue #113: the activities printed a message and returned nil, so the saga
// reported an order validated, confirmed, provisioned and completed when
// nothing had happened. Every activity and compensation must refuse instead.
func TestEveryUnfinishedActivityAndCompensationRefusesToReportSuccess(t *testing.T) {
	for _, act := range allActivities() {
		err := act.run(context.Background(), input())
		if err == nil {
			t.Fatalf("%s returned success without doing its work", act.name)
		}
		if !errors.Is(err, ErrNotImplemented) {
			t.Fatalf("%s: want ErrNotImplemented, got %v", act.name, err)
		}
		var appErr *temporal.ApplicationError
		if !errors.As(err, &appErr) {
			t.Fatalf("%s: want a Temporal application error, got %T", act.name, err)
		}
		if !appErr.NonRetryable() || appErr.Type() != NotImplementedErrorType {
			t.Fatalf("%s: want a non-retryable %s error, got retryable=%v type=%q",
				act.name, NotImplementedErrorType, !appErr.NonRetryable(), appErr.Type())
		}
		if !strings.Contains(err.Error(), act.name) || !strings.Contains(err.Error(), "ord_1") {
			t.Fatalf("%s: the error must name the step and the order, got %q", act.name, err)
		}
	}
}

// The server hosts the saga only when Ready() is nil. It must not be nil while
// any activity or compensation is still unimplemented.
func TestTheSagaIsNotHostedWhileAnyActivityIsUnfinished(t *testing.T) {
	unfinished := 0
	for _, act := range allActivities() {
		if errors.Is(act.run(context.Background(), input()), ErrNotImplemented) {
			unfinished++
		}
	}
	if unfinished > 0 && Ready() == nil {
		t.Fatalf("Ready() allows hosting the saga while %d activities are unimplemented", unfinished)
	}
	if !errors.Is(Ready(), ErrNotImplemented) {
		t.Fatalf("Ready() = %v, want ErrNotImplemented", Ready())
	}
}

// startedActivities records each activity attempt the test environment runs.
func startedActivities(env *testsuite.TestWorkflowEnvironment) func() []string {
	var mu sync.Mutex
	var names []string
	env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
		mu.Lock()
		defer mu.Unlock()
		names = append(names, info.ActivityType.Name)
	})
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), names...)
	}
}

// With the real activities, the saga fails at its first step after one attempt
// (the error is non-retryable) and nothing after it runs.
func TestTheSagaWithUnfinishedActivitiesFailsAtItsFirstStep(t *testing.T) {
	env, _ := newSagaTestEnv(t)
	env.RegisterActivity(&Activities{})
	started := startedActivities(env)

	env.ExecuteWorkflow(OrderFulfilmentSaga, input())

	if !env.IsWorkflowCompleted() {
		t.Fatal("expected the workflow to finish")
	}
	err := env.GetWorkflowError()
	if err == nil {
		t.Fatal("the saga reported success although no activity did its work")
	}
	if !errors.Is(err, ErrNotImplemented) && !strings.Contains(err.Error(), NotImplementedErrorType) {
		t.Fatalf("want a not-implemented failure, got %v", err)
	}
	if got := started(); len(got) != 1 || got[0] != "ValidateOrder" {
		t.Fatalf("want exactly one ValidateOrder attempt and nothing else, got %v", got)
	}
}

// Even if the earlier steps succeed, an unfinished provisioning step fails the
// saga, is attempted once, never reaches CompleteOrder, and the compensations
// that run report failure rather than a rollback that did not happen.
func TestAnUnfinishedStepCannotCompleteTheOrder(t *testing.T) {
	env, _ := newSagaTestEnv(t)
	env.RegisterActivity(&Activities{})
	var a *Activities
	env.OnActivity(a.ValidateOrder, mock.Anything, mock.Anything).Return(nil).Once()
	env.OnActivity(a.ConfirmOrder, mock.Anything, mock.Anything).Return(nil).Once()
	started := startedActivities(env)

	env.ExecuteWorkflow(OrderFulfilmentSaga, input())

	err := env.GetWorkflowError()
	if err == nil {
		t.Fatal("the saga reported success although provisioning did nothing")
	}
	if !strings.Contains(err.Error(), "StartProvisioning") {
		t.Fatalf("want the failure to name StartProvisioning, got %v", err)
	}
	want := []string{"ValidateOrder", "ConfirmOrder", "StartProvisioning", "CompensateConfirmOrder", "CompensateValidateOrder"}
	got := started()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("want attempts %v (each once, CompleteOrder never), got %v", want, got)
	}
}
