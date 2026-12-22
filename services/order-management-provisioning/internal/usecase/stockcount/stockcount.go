// Package stockcount records physical SIM stock counts and reconciles each
// with the brand's SIM records and custody (issue #192). Reconciliation only
// reads SIMs: it never releases, reserves, retires, reassigns or changes the
// custody of one. A person acts on the findings through the existing
// workflows; a corrected count is a new count.
package stockcount

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"zoikonex/order-management-provisioning/internal/domain/outbox"
	dom "zoikonex/order-management-provisioning/internal/domain/stockcount"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
)

// EventReconciled is published once per count, with totals only (no ICCID).
const EventReconciled = "ordering.sim_stock_count.reconciled.v1"

// Deps are the usecase's collaborators. Tx must open REPEATABLE READ
// transactions (pgstore.NewRepeatableReadTxManager); the repository refuses to
// reconcile otherwise.
type Deps struct {
	Repo   dom.Repository
	Outbox outbox.OutboxRepository
	Tx     pgstore.TxManager
	Now    func() time.Time
}

// Usecase submits and reads stock counts.
type Usecase struct{ d Deps }

// New builds the usecase.
func New(d Deps) *Usecase {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Usecase{d: d}
}

// Submit validates and reconciles one count. The same reference with the same
// payload returns the count already stored (replay true); with another
// payload it is refused with ErrReferenceConflict.
func (u *Usecase) Submit(ctx context.Context, tenantID, brandID, actor string, s dom.Submission) (*dom.Count, bool, error) {
	if !dom.ValidBrand(brandID) {
		return nil, false, dom.ErrBrandRequired
	}
	now := u.d.Now().UTC()
	if err := s.Validate(now); err != nil {
		return nil, false, err
	}
	c := dom.NewCount(tenantID, brandID, actor, &s, now)
	lines := dom.Classify(s.ICCIDs)

	var out *dom.Count
	var replay bool
	err := u.d.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		existing, err := u.d.Repo.GetByReference(ctx, tenantID, brandID, c.CountReference)
		if err != nil {
			return err
		}
		if existing != nil {
			out, replay = existing, true
			return nil
		}
		if err := u.d.Repo.Reconcile(ctx, c, lines); err != nil {
			return err
		}
		out = c
		return u.event(ctx, c)
	})
	if errors.Is(err, dom.ErrReferenceConflict) {
		// Another request stored this reference first; its transaction has
		// committed, so it can be read now.
		existing, gerr := u.d.Repo.GetByReference(ctx, tenantID, brandID, c.CountReference)
		if gerr != nil {
			return nil, false, gerr
		}
		if existing == nil {
			return nil, false, err
		}
		out, replay, err = existing, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	if replay && out.PayloadSHA256 != c.PayloadSHA256 {
		return nil, false, dom.ErrReferenceConflict
	}
	return out, replay, nil
}

func (u *Usecase) event(ctx context.Context, c *dom.Count) error {
	payload, err := json.Marshal(map[string]any{
		"count_id": c.CountID, "tenant_id": c.TenantID, "brand_id": c.BrandID, "location_code": c.LocationCode,
		"count_reference": c.CountReference, "declared_total": c.DeclaredTotal, "totals": c.Totals,
		"findings": c.Findings, "reconciled_at": c.ReconciledAt,
	})
	if err != nil {
		return err
	}
	return u.d.Outbox.Create(ctx, &outbox.Outbox{AggregateType: "SIMStockCount", AggregateID: c.CountID,
		EventType: EventReconciled, PayloadJSON: string(payload), Status: "PENDING"})
}

// Get returns one count of the brand. Another tenant's or brand's count, or
// an id that is not a count id, is not found.
func (u *Usecase) Get(ctx context.Context, tenantID, brandID, countID string) (*dom.Count, error) {
	if !dom.ValidBrand(brandID) {
		return nil, dom.ErrBrandRequired
	}
	if !dom.ValidID(countID) {
		return nil, dom.ErrNotFound
	}
	c, err := u.d.Repo.GetByID(ctx, tenantID, brandID, countID)
	if err == nil && c == nil {
		err = dom.ErrNotFound
	}
	return c, err
}

// List returns the brand's counts, newest first, optionally for one location.
func (u *Usecase) List(ctx context.Context, tenantID, brandID, locationCode string, limit, offset int) ([]dom.Count, error) {
	if !dom.ValidBrand(brandID) {
		return nil, dom.ErrBrandRequired
	}
	if locationCode != "" {
		loc, ok := dom.NormalizeLocation(locationCode)
		if !ok {
			return nil, dom.ErrInvalidFilter
		}
		locationCode = loc
	}
	limit, offset = page(limit, offset, 50, 200)
	return u.d.Repo.List(ctx, tenantID, brandID, locationCode, limit, offset)
}

// Lines returns a count's lines in line order, optionally of one outcome.
func (u *Usecase) Lines(ctx context.Context, tenantID, brandID, countID, outcome string, limit, offset int) ([]dom.Line, error) {
	if outcome != "" && !dom.ValidOutcome(outcome) {
		if !dom.ValidBrand(brandID) {
			return nil, dom.ErrBrandRequired
		}
		return nil, dom.ErrInvalidFilter
	}
	if _, err := u.Get(ctx, tenantID, brandID, countID); err != nil {
		return nil, err
	}
	limit, offset = page(limit, offset, 200, 1000)
	return u.d.Repo.Lines(ctx, tenantID, brandID, countID, outcome, limit, offset)
}

// Findings returns a count's findings, optionally of one category and scope.
func (u *Usecase) Findings(ctx context.Context, tenantID, brandID, countID, category, scope string, limit, offset int) ([]dom.Finding, error) {
	if (category != "" && !dom.ValidCategory(category)) || (scope != "" && !dom.ValidScope(scope)) {
		if !dom.ValidBrand(brandID) {
			return nil, dom.ErrBrandRequired
		}
		return nil, dom.ErrInvalidFilter
	}
	if _, err := u.Get(ctx, tenantID, brandID, countID); err != nil {
		return nil, err
	}
	limit, offset = page(limit, offset, 200, 1000)
	return u.d.Repo.Findings(ctx, tenantID, brandID, countID, category, scope, limit, offset)
}

func page(limit, offset, def, max int) (int, int) {
	if limit <= 0 || limit > max {
		limit = def
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}
