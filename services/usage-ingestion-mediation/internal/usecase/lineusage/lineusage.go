// Package lineusage keeps what each line used and sums it by month.
package lineusage

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/zoiko/zoikonex/packages/platform/monthrange"

	dom "zoikonex/usage-ingestion-mediation/internal/domain/lineusage"
)

type TxManager interface {
	WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error
}

type Usecase struct {
	Repo   dom.Repository
	Tx     TxManager
	Logger *slog.Logger
}

// Record adds a reading. One that is not newer than the last changes nothing,
// so the same one may come twice. Use before a line's first reading is not
// known to belong to any day and is not counted.
func (u *Usecase) Record(ctx context.Context, r dom.Reading) error {
	if err := r.Check(); err != nil {
		return err
	}
	return u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		last, err := u.Repo.Lock(ctx, r.TenantID, r.Line)
		if err != nil || last != nil && !r.ReadAt.After(*last) {
			return err
		}
		for _, b := range r.Buckets {
			if _, _, ok := b.Counted(); !ok {
				u.Logger.Warn("an allowance is not counted: its unit or category is not known", slog.String("alert", "LINE_USAGE_UNIT_UNKNOWN"),
					slog.String("category", b.Category), slog.String("unit", b.Unit))
				continue
			}
			if err := u.Repo.Add(ctx, r, b, last == nil); err != nil {
				return err
			}
		}
		return nil
	})
}

// Months sums a brand's months, both named as YYYY-MM and included.
func (u *Usecase) Months(ctx context.Context, tenantID, brandID, from, to string) ([]dom.Month, error) {
	start, end, err := monthrange.Parse(from, to)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", dom.ErrInvalid, err)
	}
	return u.Repo.Months(ctx, tenantID, brandID, start, end)
}
