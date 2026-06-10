package document

import "context"

type DocumentRepository interface {
	Create(ctx context.Context, d *KYCDocument) error
	GetByID(ctx context.Context, tenantID, documentID string) (*KYCDocument, error)
	ListByCaseID(ctx context.Context, tenantID, caseID string) ([]*KYCDocument, error)
	ListByCustomerID(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*KYCDocument, error)
	Update(ctx context.Context, d *KYCDocument) error
}
