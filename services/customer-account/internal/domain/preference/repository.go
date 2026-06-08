package preference

import "context"

type PreferenceRepository interface {
	Upsert(ctx context.Context, p *CustomerPreference) error
	GetByCustomer(ctx context.Context, customerID string) ([]CustomerPreference, error)
}
