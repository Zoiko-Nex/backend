package sim

import "context"

// What Holders finds a customer by.
const (
	HolderBySIM   = "SIM"
	HolderByPhone = "PHONE"
	HolderByOrder = "ORDER"
)

type SIMRepository interface {
	Create(ctx context.Context, s *SIMRecord) error
	GetByID(ctx context.Context, tenantID, simID string) (*SIMRecord, error)
	GetByICCID(ctx context.Context, tenantID, iccid string) (*SIMRecord, error)
	GetByMSISDN(ctx context.Context, tenantID, msisdn string) (*SIMRecord, error)
	Update(ctx context.Context, s *SIMRecord) error
	// Holders answers the ids of the customers who hold the SIM (its ICCID), the
	// line (its number) or the order (its id or external reference), newest first.
	Holders(ctx context.Context, tenantID, by, value string) ([]string, error)
	ListByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*SIMRecord, error)
}
