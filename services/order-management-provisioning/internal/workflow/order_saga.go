// Package workflow defines the Temporal Orchestration Saga for ZoikoNex Orders.
//
// The OrderFulfilmentSaga coordinates state transitions across the order,
// billing, and provisioning systems.
// If any step fails, compensating actions are triggered to safely roll back
// the distributed state (e.g., cancelling the order, rolling back provisioning).
package workflow

import (
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// OrderTaskQueue is the Temporal task queue on which the Order Saga workflow
// and its activities are registered and scheduled.
const OrderTaskQueue = "ORDER_TASK_QUEUE"

// OrderFulfilmentInput is the input payload to start the Order Saga.
type OrderFulfilmentInput struct {
	OrderID             string
	TenantID            string
	CorrelationID       string
	DataResidencyRegion string
}

// OrderFulfilmentSaga is the main workflow definition.
func OrderFulfilmentSaga(ctx workflow.Context, input OrderFulfilmentInput) error {
	logger := workflow.GetLogger(ctx)
	logger.Info("Starting Order Fulfilment Saga", "OrderID", input.OrderID)

	// Set up activity options (retries, timeouts)
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: time.Minute * 2,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second * 2,
			BackoffCoefficient: 2.0,
			MaximumInterval:    time.Minute,
			MaximumAttempts:    5, // After 5 attempts, the saga will compensate
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	// Initialize the compensations list
	var compensations []func(ctx workflow.Context) error
	defer func() {
		// When the saga completes (or panics), if there are compensations registered,
		// it means an error occurred and we need to roll back.
		// A disconnected context is used so compensations run even if the main ctx is cancelled.
		if len(compensations) > 0 {
			compCtx, _ := workflow.NewDisconnectedContext(ctx)
			logger.Info("Executing Compensating Transactions...")
			// Execute in reverse order (LIFO)
			for i := len(compensations) - 1; i >= 0; i-- {
				err := compensations[i](compCtx)
				if err != nil {
					logger.Error("Compensation failed", "Error", err)
					// In a real system, failed compensations trigger manual alerts or DLQ.
				}
			}
		}
	}()

	var activities *Activities

	// Step 1: Validate Order (e.g. check catalogs, stock, credit limit)
	err := workflow.ExecuteActivity(ctx, activities.ValidateOrder, input).Get(ctx, nil)
	if err != nil {
		return err // Step 1 failed, nothing to compensate yet
	}

	// Register compensation for ValidateOrder
	compensations = append(compensations, func(compCtx workflow.Context) error {
		return workflow.ExecuteActivity(compCtx, activities.CompensateValidateOrder, input).Get(compCtx, nil)
	})

	// Step 2: Confirm Order (lock funds, approve commercials)
	err = workflow.ExecuteActivity(ctx, activities.ConfirmOrder, input).Get(ctx, nil)
	if err != nil {
		return err // Compensations list will execute
	}

	// Register compensation for ConfirmOrder
	compensations = append(compensations, func(compCtx workflow.Context) error {
		return workflow.ExecuteActivity(compCtx, activities.CompensateConfirmOrder, input).Get(compCtx, nil)
	})

	// Step 3: Start Provisioning (network callouts to allocate MSISDN/IMSI)
	// We bump the timeout because provisioning can involve async network gateway replies
	provCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: time.Minute * 10,
		RetryPolicy:         ao.RetryPolicy,
	})
	
	err = workflow.ExecuteActivity(provCtx, activities.StartProvisioning, input).Get(provCtx, nil)
	if err != nil {
		return err
	}

	// Register compensation for Provisioning
	compensations = append(compensations, func(compCtx workflow.Context) error {
		return workflow.ExecuteActivity(compCtx, activities.CompensateProvisioning, input).Get(compCtx, nil)
	})

	// Step 4: Complete Order (Commercial Activation)
	err = workflow.ExecuteActivity(ctx, activities.CompleteOrder, input).Get(ctx, nil)
	if err != nil {
		return err
	}

	// Success! Clear compensations because the Saga completed successfully.
	compensations = nil
	logger.Info("Order Fulfilment Saga Completed Successfully", "OrderID", input.OrderID)

	return nil
}
