package relationship

import "context"

type RelationshipRepository interface {
	Create(ctx context.Context, r *CustomerRelationship) error
	GetByCustomer(ctx context.Context, customerID string) ([]CustomerRelationship, error)
}
