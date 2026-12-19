package invocation

import (
	"context"
	"time"
)

// Operation is everything the platform recorded about one provider write, found
// by the Idempotency-Key it was sent with: the key's claim, the ledger row of
// the attempt, and the provider notification that completed it, if any.
//
// It is what a caller asks for after a write, instead of sending the write
// again. A claim that does not exist means nothing reached the provider under
// that key: a claim is released when a call is refused before dispatch.
type Operation struct {
	// ConnectorID is the connection the key was claimed on. The key is looked
	// up across the tenant's connections, so a write sent through a connection
	// that has since been replaced is still found and never reads as unsent.
	ConnectorID string
	// ClaimState is KeyInFlight or KeyCompleted.
	ClaimState string
	ClaimedAt  time.Time

	InvocationID          string
	Outcome               string
	ProviderResultCode    string
	ProviderTransactionID string
	IsUAT                 bool

	// Completion recorded from a provider notification (migration 000025).
	CompletedOutcome    string
	CompletedResultCode string
	CompletionFinal     bool
	CompletedAt         *time.Time

	// CallbackICCIDHMAC is the keyed HMAC of the ICCID the completing
	// notification named (payload subscriber.iccidHmac); empty when there is no
	// completing notification or it named none. Comparing it with the HMAC of
	// the ICCID the caller activated is what ties the notification to this SIM.
	CallbackICCIDHMAC string
	// CallbackRequestType is the provider's request type of the completing
	// notification (for MVNO-C, "ActivateSubscriber"). A notification of
	// another type says nothing about an activation.
	CallbackRequestType string
}

// OperationReader reads an Operation. Tenant comes from context.
type OperationReader interface {
	// OperationByKey returns the claim for the key on connectorID or, failing
	// that, on any other connection of the tenant (the most recent), and nil,
	// nil when the tenant has no claim for the key at all.
	OperationByKey(ctx context.Context, connectorID, key string) (*Operation, error)
}
