package recurring

import (
	"context"

	"github.com/zoiko/zoikonex/packages/platform/monthrange"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// Figures sums a brand's months, both named as YYYY-MM and included. They are
// counted from the bills each time, so they can never differ from them.
func (u *Usecase) Figures(ctx context.Context, tenantID, brandID, from, to string) (*dom.Figures, error) {
	start, end, err := monthrange.Parse(from, to)
	if err != nil {
		return nil, dom.Invalid("%v", err)
	}
	return u.Repo.Figures(ctx, tenantID, brandID, start, end, u.Now().UTC())
}
