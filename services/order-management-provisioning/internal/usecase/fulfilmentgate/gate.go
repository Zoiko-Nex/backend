// Package fulfilmentgate decides whether an order of a brand enrolled in
// product fulfilment routing (issue #70) may become ACTIVE.
//
// It is the single rule for both paths that activate an order: the generic
// order ACTIVATE action and manual task completion. For a brand that is not
// enrolled it allows activation, so those brands keep their existing
// behaviour. For an enrolled brand it fails closed unless every product on the
// order has exactly one live, policy-routed provisioning record that is
// ACTIVATED on the product's currently registered route, and every MANUAL
// record was completed through the manual queue.
//
// It reads only Order Management's own repositories: order items, provisioning
// records, manual tasks and the routing policy.
package fulfilmentgate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"zoikonex/order-management-provisioning/internal/domain/fulfilmentroute"
	"zoikonex/order-management-provisioning/internal/domain/manualtask"
	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/orderitem"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
)

// ErrFulfilmentIncomplete: the order's products are not all fulfilled, or the
// fulfilment records are inconsistent with the registered routes. The wrapped
// message names the first product that blocks activation; it carries ids only.
var ErrFulfilmentIncomplete = errors.New("the order cannot be activated until every product is fulfilled on its registered route")

// ItemLister lists an order's items (orderitem.OrderItemRepository).
type ItemLister interface {
	ListByOrder(ctx context.Context, tenantID, orderID string) ([]*orderitem.OrderItem, error)
}

// TaskLister lists an order's manual tasks (manualtask.Repository).
type TaskLister interface {
	ListByOrder(ctx context.Context, tenantID, orderID string) ([]*manualtask.Task, error)
}

// Gate holds the repositories the check reads. Every field is required: with
// any of them missing, activation of every order is refused
// (fulfilmentroute.ErrRoutingUnavailable), because enrolment or completion
// cannot be established.
type Gate struct {
	Policies fulfilmentroute.Repository
	Items    ItemLister
	Records  provisioning.OrderRecordLister
	Tasks    TaskLister
}

// ErrOrderItemsClosed: an order of a brand enrolled in product routing no
// longer accepts new items, because it has progressed beyond CONFIRMED.
var ErrOrderItemsClosed = errors.New("items can be added to an order of a brand enrolled in product fulfilment routing only while the order is PENDING, VALIDATING or CONFIRMED")

// itemsOpen lists the order statuses in which an enrolled brand's order still
// accepts items. It is an explicit allow-list taken from the order state
// machine (order.legalTransitions): these are the states before PROVISIONING,
// the state from which an order is activated. PROVISIONING, ACTIVE and
// COMPLETED are beyond CONFIRMED; FAILED and CANCELLED are terminal. Any other
// or unknown status is refused, so a new status added to the state machine is
// closed until it is listed here.
var itemsOpen = map[string]bool{
	order.StatusPending:    true,
	order.StatusValidating: true,
	order.StatusConfirmed:  true,
}

// CheckItemAddition returns nil when an item may be added to o. For a brand
// that is not enrolled it always allows the addition (existing behaviour). For
// an enrolled brand it refuses once the order has progressed beyond CONFIRMED,
// so the product set the activation check reads cannot change after
// provisioning starts. Only Policies is needed.
//
// Call it inside the item-inserting transaction, after the order row is
// locked, so it serialises with ActivateOrder and manual task completion,
// which lock the same row first.
func (g *Gate) CheckItemAddition(ctx context.Context, o *order.Order) error {
	if g == nil || g.Policies == nil {
		return fulfilmentroute.ErrRoutingUnavailable
	}
	if o == nil {
		return errors.New("order not found")
	}
	enrolled, err := g.Policies.IsEnrolled(ctx, o.TenantID, o.BrandID)
	if err != nil {
		return unavailable(err)
	}
	if !enrolled || itemsOpen[o.Status] {
		return nil
	}
	return fmt.Errorf("%w (order %s is %s)", ErrOrderItemsClosed, o.OrderID, o.Status)
}

func incomplete(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrFulfilmentIncomplete, fmt.Sprintf(format, args...))
}

func unavailable(err error) error {
	return errors.Join(fulfilmentroute.ErrRoutingUnavailable, err)
}

// CheckActivation returns nil when o may be activated. Call it inside the
// activating transaction, after the order row is locked, so the records it
// reads are the ones the activation commits against.
func (g *Gate) CheckActivation(ctx context.Context, o *order.Order) error {
	if g == nil || g.Policies == nil || g.Items == nil || g.Records == nil || g.Tasks == nil {
		return fulfilmentroute.ErrRoutingUnavailable
	}
	if o == nil {
		return errors.New("order not found")
	}
	tenantID, orderID, brandID := o.TenantID, o.OrderID, o.BrandID
	enrolled, err := g.Policies.IsEnrolled(ctx, tenantID, brandID)
	if err != nil {
		return unavailable(err)
	}
	if !enrolled {
		return nil
	}

	items, err := g.Items.ListByOrder(ctx, tenantID, orderID)
	if err != nil {
		return unavailable(err)
	}
	var products []string
	onOrder := map[string]bool{}
	for _, it := range items {
		if it == nil {
			continue
		}
		if !strings.EqualFold(it.TenantID, tenantID) || !strings.EqualFold(it.OrderID, orderID) {
			return incomplete("order item %s does not belong to the order", it.OrderItemID)
		}
		p := strings.ToLower(strings.TrimSpace(it.ProductID))
		if p == "" {
			return incomplete("order item %s has no product", it.OrderItemID)
		}
		if !onOrder[p] {
			onOrder[p] = true
			products = append(products, p)
		}
	}
	if len(products) == 0 {
		return incomplete("the order has no products")
	}

	records, err := g.Records.ListByOrder(ctx, tenantID, orderID)
	if err != nil {
		return unavailable(err)
	}
	live := map[string][]*provisioning.ProvisioningRecord{}
	for _, r := range records {
		if r == nil {
			continue
		}
		if !strings.EqualFold(r.TenantID, tenantID) || !strings.EqualFold(r.OrderID, orderID) || !strings.EqualFold(r.BrandID, brandID) {
			return incomplete("provisioning record %s does not match the order's tenant and brand", r.ProvisioningID)
		}
		if r.Status == provisioning.StatusFailed {
			continue // a failed attempt; a later record must fulfil the product
		}
		p := strings.ToLower(r.ProductID)
		if !onOrder[p] {
			return incomplete("provisioning record %s is for a product that is not on the order", r.ProvisioningID)
		}
		live[p] = append(live[p], r)
	}

	tasks, err := g.Tasks.ListByOrder(ctx, tenantID, orderID)
	if err != nil {
		return unavailable(err)
	}

	for _, product := range products {
		pol, err := g.Policies.GetActive(ctx, tenantID, brandID, product)
		if err != nil {
			return unavailable(err)
		}
		if pol == nil {
			return incomplete("product %s has no registered fulfilment route", product)
		}
		recs := live[product]
		switch {
		case len(recs) == 0:
			return incomplete("product %s has no provisioning record", product)
		case len(recs) > 1:
			return incomplete("product %s has %d live provisioning records", product, len(recs))
		}
		r := recs[0]
		if !r.IsPolicyRouted() {
			return incomplete("provisioning record %s for product %s was not created under a product route", r.ProvisioningID, product)
		}
		if r.FulfilmentRoute != pol.FulfilmentRoute || r.SupplierCode != pol.SupplierCode {
			return incomplete("provisioning record %s for product %s is not on the product's registered route", r.ProvisioningID, product)
		}
		if r.Status != provisioning.StatusActivated {
			return incomplete("provisioning record %s for product %s is %s, not ACTIVATED", r.ProvisioningID, product, r.Status)
		}
		if strings.TrimSpace(r.ProviderRef) == "" {
			return incomplete("provisioning record %s for product %s has no provider reference", r.ProvisioningID, product)
		}
		if r.IsManual() {
			if err := manualCompleted(r, tasks); err != nil {
				return err
			}
		}
	}
	return nil
}

// manualCompleted requires the MANUAL record to have been completed through
// the queue: a COMPLETED task for it, by the same supplier, with evidence, and
// no task still open.
func manualCompleted(r *provisioning.ProvisioningRecord, tasks []*manualtask.Task) error {
	completed := false
	for _, t := range tasks {
		if t == nil || !strings.EqualFold(t.ProvisioningID, r.ProvisioningID) {
			continue
		}
		if manualtask.IsOpenStatus(t.Status) {
			return incomplete("provisioning record %s has an open manual task", r.ProvisioningID)
		}
		if t.Status == manualtask.StatusCompleted && t.SupplierCode == r.SupplierCode &&
			strings.TrimSpace(t.EvidenceID) != "" && strings.TrimSpace(t.ProviderReference) != "" {
			completed = true
		}
	}
	if !completed {
		return incomplete("provisioning record %s was not completed through the manual queue", r.ProvisioningID)
	}
	return nil
}
