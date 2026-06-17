package evidence

import "context"

type Repository interface {
	Create(ctx context.Context, item *EvidenceItem) error
	ListByDisputeID(ctx context.Context, tenantID, disputeID string) ([]EvidenceItem, error)
}
