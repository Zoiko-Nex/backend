package recurring

import (
	"context"
	"fmt"
	"strings"
	"time"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// PublishRefundPolicy puts a brand's new refund terms in force from a later day.
// It is the tenant's own decision; nobody on the platform approves it.
func (u *Usecase) PublishRefundPolicy(ctx context.Context, p dom.RefundPolicy) (*dom.RefundPolicy, error) {
	if p.BrandID == "" {
		return nil, dom.Invalid("brand_id is required")
	}
	if p.PublishedBy == "" {
		return nil, dom.ErrIdentityRequired
	}
	today, err := u.today(ctx, p.TenantID, p.BrandID)
	if err != nil {
		return nil, err
	}
	if err := p.Validate(today); err != nil {
		return nil, err
	}
	err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		versions, err := u.Repo.RefundPolicies(ctx, p.TenantID, p.BrandID)
		if err != nil {
			return err
		}
		for _, v := range versions {
			if v.WithdrawnAt == nil && v.EffectiveFrom > p.EffectiveFrom {
				return fmt.Errorf("%w: version %d starts later, on %s; withdraw it first", dom.ErrConflict, v.Version, v.EffectiveFrom)
			}
		}
		if err := u.Repo.AddRefundPolicy(ctx, &p); err != nil {
			return err
		}
		return u.emitRefundPolicy(ctx, &p, "published")
	})
	return &p, err
}

// WithdrawRefundPolicy takes back a version that has not started.
func (u *Usecase) WithdrawRefundPolicy(ctx context.Context, tenantID, brandID, id, reason, actor string) (*dom.RefundPolicy, error) {
	switch {
	case actor == "":
		return nil, dom.ErrIdentityRequired
	case strings.TrimSpace(reason) == "":
		return nil, dom.Invalid("reason is required")
	}
	today, err := u.today(ctx, tenantID, brandID)
	if err != nil {
		return nil, err
	}
	var out *dom.RefundPolicy
	err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		versions, err := u.Repo.RefundPolicies(ctx, tenantID, brandID)
		if err != nil {
			return err
		}
		for i := range versions {
			if versions[i].ID == id {
				out = &versions[i]
			}
		}
		switch {
		case out == nil:
			return dom.ErrNotFound
		case out.EffectiveFrom <= today.Format(time.DateOnly):
			return fmt.Errorf("%w: version %d is already in force; publish a new version instead", dom.ErrConflict, out.Version)
		}
		now := u.Now().UTC()
		out.WithdrawnBy, out.WithdrawnReason, out.WithdrawnAt = actor, reason, &now
		if err := u.Repo.WithdrawRefundPolicy(ctx, out); err != nil {
			return err
		}
		return u.emitRefundPolicy(ctx, out, "withdrawn")
	})
	return out, err
}

func (u *Usecase) RefundPolicies(ctx context.Context, tenantID, brandID string) ([]dom.RefundPolicy, error) {
	return u.Repo.RefundPolicies(ctx, tenantID, brandID)
}

// policyOn is the version in force on a day, or nil when there was none.
func (u *Usecase) policyOn(ctx context.Context, tenantID, brandID, day string) (*dom.RefundPolicy, error) {
	versions, err := u.Repo.RefundPolicies(ctx, tenantID, brandID)
	if err != nil {
		return nil, err
	}
	for i := range versions { // newest first, and a newer one never starts earlier
		if versions[i].WithdrawnAt == nil && versions[i].EffectiveFrom <= day {
			return &versions[i], nil
		}
	}
	return nil, nil
}

func (u *Usecase) emitRefundPolicy(ctx context.Context, p *dom.RefundPolicy, what string) error {
	return u.emit(ctx, "RefundPolicy", p.ID, "billing.refund_policy."+what+".v1", p.TenantID, p.BrandID, map[string]any{
		"tenant_id": p.TenantID, "policy": p, "correlation_id": correlation(ctx), "timestamp": u.Now().UTC()})
}
