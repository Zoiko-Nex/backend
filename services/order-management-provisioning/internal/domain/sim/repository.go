package sim

import "context"

type SIMRepository interface {
	Create(ctx context.Context, s *SIMRecord) error
	GetByID(ctx context.Context, tenantID, simID string) (*SIMRecord, error)
	GetByICCID(ctx context.Context, tenantID, iccid string) (*SIMRecord, error)
	GetByMSISDN(ctx context.Context, tenantID, msisdn string) (*SIMRecord, error)
	Update(ctx context.Context, s *SIMRecord) error
	ListByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*SIMRecord, error)
}
