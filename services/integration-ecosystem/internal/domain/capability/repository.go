package capability

import "context"

// OperationRepository is the persistence contract for the capability matrix.
// Every method is tenant-scoped from the request context (see
// repository/postgres/context.go) — no method takes a tenant id, so a handler
// cannot accidentally widen the scope by passing one in.
type OperationRepository interface {
	Create(ctx context.Context, o *Operation) error
	// GetByName is the invocation hot path: connector + operation name.
	GetByName(ctx context.Context, connectorID, operationName string) (*Operation, error)
	GetByID(ctx context.Context, operationID string) (*Operation, error)
	ListByConnector(ctx context.Context, connectorID string) ([]Operation, error)
	Update(ctx context.Context, o *Operation) error
	Delete(ctx context.Context, operationID string) error
}
