package workflow

import (
	"context"
	"fmt"
)

// Activities defines the Temporal activities used by the Order Saga.
// In a real implementation, this struct holds references to usecases and repos.
type Activities struct {
	// ... repositories, gRPC clients, usecases
}

// ─── Forward Actions ─────────────────────────────────────────────────────────

// ValidateOrder checks business logic: catalog validation, stock levels, credit check.
func (a *Activities) ValidateOrder(ctx context.Context, input OrderFulfilmentInput) error {
	// 1. Fetch Order aggregate
	// 2. Call order.BeginValidation()
	// 3. Save Order (which emits order.validation_started.v1 event)
	fmt.Printf("[Activity] Validating Order %s\n", input.OrderID)
	return nil
}

// ConfirmOrder approves the commercials and reserves resources.
func (a *Activities) ConfirmOrder(ctx context.Context, input OrderFulfilmentInput) error {
	// 1. Fetch Order
	// 2. Call order.Confirm()
	// 3. Save Order (emits order.confirmed.v1)
	fmt.Printf("[Activity] Confirming Order %s\n", input.OrderID)
	return nil
}

// StartProvisioning interacts with the Provisioning domain to allocate network resources.
func (a *Activities) StartProvisioning(ctx context.Context, input OrderFulfilmentInput) error {
	// 1. Fetch Order
	// 2. Call order.StartProvisioning()
	// 3. Fetch/Create ProvisioningRecord
	// 4. Call provisioning.Start()
	// 5. Send command to network gateway...
	fmt.Printf("[Activity] Starting Provisioning for Order %s\n", input.OrderID)
	return nil
}

// CompleteOrder finalizes the order setup and marks it ACTIVE for billing.
func (a *Activities) CompleteOrder(ctx context.Context, input OrderFulfilmentInput) error {
	// 1. Fetch Order
	// 2. Call order.Complete()
	// 3. Call order.Activate()
	fmt.Printf("[Activity] Completing Order %s\n", input.OrderID)
	return nil
}

// ─── Compensating Actions (Saga Rollbacks) ───────────────────────────────────

// CompensateValidateOrder rolls back validation.
func (a *Activities) CompensateValidateOrder(ctx context.Context, input OrderFulfilmentInput) error {
	// 1. Fetch Order
	// 2. Call order.Fail("validation rollback")
	fmt.Printf("[Compensation] Rolling back ValidateOrder for %s\n", input.OrderID)
	return nil
}

// CompensateConfirmOrder releases locked funds and rolls back confirmation.
func (a *Activities) CompensateConfirmOrder(ctx context.Context, input OrderFulfilmentInput) error {
	// 1. Fetch Order
	// 2. Call order.Cancel("confirmation rollback")
	fmt.Printf("[Compensation] Rolling back ConfirmOrder for %s\n", input.OrderID)
	return nil
}

// CompensateProvisioning deallocates network resources.
func (a *Activities) CompensateProvisioning(ctx context.Context, input OrderFulfilmentInput) error {
	// 1. Fetch ProvisioningRecord
	// 2. Call provisioning.Fail("provisioning rollback")
	// 3. Instruct network gateway to tear down
	fmt.Printf("[Compensation] Rolling back Provisioning for %s\n", input.OrderID)
	return nil
}
