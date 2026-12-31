package contact

import (
	"context"

	dom "zoikonex/customer-account/internal/domain/contact"
	"zoikonex/customer-account/internal/domain/record"
)

// Lines reads and changes a customer's lines in ordering, and reads their plans
// in billing. holders.Client implements it.
type Lines interface {
	Line(ctx context.Context, tenantID, customerID, simID string) (*record.LineFacts, error)
	LinePlan(ctx context.Context, tenantID, customerID string, references []string, productID, priceRuleID string) (*record.LinePlan, error)
	LineUsage(ctx context.Context, tenantID, customerID, simID string) (*record.LineUsage, error)
	ESIMCode(ctx context.Context, tenantID, customerID, simID string, c *record.Check, actor string) (*record.ESIMCode, error)
	ChangeLine(ctx context.Context, tenantID, customerID string, r record.LineRequest) error
	CloseLineAction(ctx context.Context, tenantID, customerID, actionID, reason, actor string) error
}

// SetLines turns on changes to lines (closure item 15).
func (i *Identity) SetLines(l Lines) { i.lines = l }

// openCheck answers this member of staff's open check of the customer.
func (i *Identity) openCheck(ctx context.Context, who Who) (*record.Check, error) {
	if i.lines == nil {
		return nil, record.ErrLineService
	}
	var c *record.Check
	err := i.inTx(ctx, who, func(ctx context.Context, h *dom.Holder) (err error) {
		if c, err = i.checks.Latest(ctx, who.TenantID, who.CustomerID, who.Actor); err != nil {
			return err
		}
		if !c.Open(i.now()) {
			return record.ErrNotOpen
		}
		return nil
	})
	return c, err
}

// LineQuote answers what billing has for a line and, given a plan, what the
// change to it would cost.
func (i *Identity) LineQuote(ctx context.Context, who Who, simID, productID, priceRuleID string) (*record.LinePlan, error) {
	if _, err := i.openCheck(ctx, who); err != nil {
		return nil, err
	}
	return i.linePlan(ctx, who, simID, productID, priceRuleID)
}

// LineUsage answers what the carrier counts on a line now, on this member of
// staff's open check.
func (i *Identity) LineUsage(ctx context.Context, who Who, simID string) (*record.LineUsage, error) {
	if _, err := i.openCheck(ctx, who); err != nil {
		return nil, err
	}
	return i.lines.LineUsage(ctx, who.TenantID, who.CustomerID, simID)
}

// ESIMCode answers the code of the line's eSIM. Whoever has it can take the
// line, so the customer must have proved who they are.
func (i *Identity) ESIMCode(ctx context.Context, who Who, simID string) (*record.ESIMCode, error) {
	c, err := i.openCheck(ctx, who)
	if err != nil {
		return nil, err
	}
	if c.Method == record.WithoutCustomer {
		return nil, record.ErrNeedsCustomer
	}
	return i.lines.ESIMCode(ctx, who.TenantID, who.CustomerID, simID, c, who.Actor)
}

func (i *Identity) linePlan(ctx context.Context, who Who, simID, productID, priceRuleID string) (*record.LinePlan, error) {
	l, err := i.lines.Line(ctx, who.TenantID, who.CustomerID, simID)
	if err != nil {
		return nil, err
	}
	return i.lines.LinePlan(ctx, who.TenantID, who.CustomerID, l.References, productID, priceRuleID)
}

// ChangeLine asks ordering for a change to a line, on this member of staff's
// open check. Ordering records it, and sends it to the carrier.
func (i *Identity) ChangeLine(ctx context.Context, who Who, r record.LineRequest) error {
	c, err := i.openCheck(ctx, who)
	if err != nil {
		return err
	}
	if err := r.Allow(c); err != nil {
		return err
	}
	if r.Kind != record.LineChangePlan {
		r.ProductID, r.PriceRuleID = "", ""
	}
	p, err := i.linePlan(ctx, who, r.SIMID, r.ProductID, r.PriceRuleID)
	if err != nil {
		return err
	}
	if err := r.AllowPlan(p); err != nil {
		return err
	}
	r.PlanName, r.SubscriptionID = "", ""
	if p.Plan != nil {
		r.SubscriptionID = p.Plan.ID
	}
	if p.NewPlan != nil {
		r.PlanName = p.NewPlan.PlanName
	}
	r.CheckID, r.CheckMethod, r.Actor = c.ID, c.Method, who.Actor
	return i.lines.ChangeLine(ctx, who.TenantID, who.CustomerID, r)
}

// CloseLineAction ends a change the carrier never answered clearly, after staff
// looked at the line there.
func (i *Identity) CloseLineAction(ctx context.Context, who Who, actionID, reason string) error {
	if _, err := i.openCheck(ctx, who); err != nil {
		return err
	}
	reason, err := record.CleanReason(reason)
	if err != nil {
		return err
	}
	return i.lines.CloseLineAction(ctx, who.TenantID, who.CustomerID, actionID, reason, who.Actor)
}
