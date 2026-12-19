package provisioning

// Product-level fulfilment routing (issue #70).
//
// For a brand enrolled in the routing policy, CreateProvisioningRecord does not
// take the route from the caller. It resolves it from the authenticated
// tenant, the order's brand and the product:
//
//   - the product must be one of the order's items;
//   - the product must have an ACTIVE route for that tenant and brand, or the
//     request is refused (fulfilmentroute.ErrProductNotClassified);
//   - a caller-supplied fulfilment_route or supplier_code must equal the
//     registered one, or the request is refused (ErrRoutingConflict).
//
// The record remembers the policy it was created under (RoutingPolicyID).
//
//   - MANUAL: starting the record opens the #68 manual task in the same
//     transaction; completion goes through the queue's evidence and state
//     transitions. Nothing here changes that path.
//   - API: the record is started and activated only from a real response of
//     an APIFulfilmentClient. The generic ACTIVATE action is refused
//     (ErrAPIFulfilmentRequired). No client is wired today, so starting an
//     API-routed record returns ErrAPIFulfilmentUnavailable and changes
//     nothing.
//
// Brands that are not enrolled keep the pre-#70 behaviour exactly.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"zoikonex/order-management-provisioning/internal/domain/fulfilmentroute"
	"zoikonex/order-management-provisioning/internal/domain/manualtask"
	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/orderitem"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	manualtaskuc "zoikonex/order-management-provisioning/internal/usecase/manualtask"
)

// zeroBrand is identity-tenancy's tenant-level brand: a caller holding it is
// not restricted to one brand.
const zeroBrand = "00000000-0000-0000-0000-000000000000"

var (
	// ErrAPIFulfilmentUnavailable: the product is API-routed but no supported
	// client to the provider gateway is configured. Nothing was sent to any
	// provider and the record is unchanged.
	ErrAPIFulfilmentUnavailable = errors.New("API fulfilment is not available: no supported provider gateway client is configured; nothing was sent and the record is unchanged")
	// ErrAPIFulfilmentRequired: a policy-routed API record is activated only
	// by a confirmed adapter response, never by the generic ACTIVATE action.
	ErrAPIFulfilmentRequired = errors.New("this product is fulfilled through its provider API and is activated only by a confirmed adapter response, not by the generic ACTIVATE action")
	// ErrAPIFulfilmentFailed: the provider gateway returned an error or no
	// usable confirmation. The record is unchanged.
	ErrAPIFulfilmentFailed = errors.New("the provider API did not confirm the request; the record is unchanged")
)

// OrderItemLookup lists an order's items. orderitem.OrderItemRepository
// satisfies it.
type OrderItemLookup interface {
	ListByOrder(ctx context.Context, tenantID, orderID string) ([]*orderitem.OrderItem, error)
}

// API fulfilment outcomes reported by an APIFulfilmentClient.
const (
	// APIOutcomeAccepted: the provider accepted the request but has not
	// confirmed the product in service. The record moves to IN_PROGRESS only.
	APIOutcomeAccepted = "ACCEPTED"
	// APIOutcomeCompleted: the provider confirmed the product in service. The
	// record moves to ACTIVATED.
	APIOutcomeCompleted = "COMPLETED"
)

// APIFulfilmentRequest is what Order Management asks the provider gateway to
// fulfil. It carries references only; the gateway resolves supplier payloads
// (site, contact, appointment) from their owners.
type APIFulfilmentRequest struct {
	// IdempotencyKey is the provisioning id. A retried start sends the same
	// key, so an implementation must not place a second supplier order for it.
	IdempotencyKey  string
	TenantID        string
	BrandID         string
	OrderID         string
	ProvisioningID  string
	ProductID       string
	SupplierCode    string
	RoutingPolicyID string
	CorrelationID   string
}

// APIFulfilmentResult is the adapter's response.
type APIFulfilmentResult struct {
	Outcome           string // APIOutcomeAccepted or APIOutcomeCompleted
	SupplierReference string // the provider's reference for the request; required
	NetworkIdentity   string // optional, set on completion
}

// APIFulfilmentClient is the port Order Management needs to fulfil an
// API-routed product through the Integration Ecosystem's canonical provider
// gateway.
//
// There is no implementation. The canonical gateway (including the BT
// Wholesale adapter) is reachable only in-process inside integration-ecosystem;
// it has no northbound API and no service-to-service authentication that Order
// Management could use, and the raw connector invoke endpoint refuses
// broadband writes by design. Until such a contract exists, this stays nil and
// API-routed products cannot be started (ErrAPIFulfilmentUnavailable).
//
// An implementation must return ErrAPIFulfilmentUnavailable (or wrap it) when
// it cannot reach the gateway, and must return a result only for a real
// provider response.
type APIFulfilmentClient interface {
	Fulfil(ctx context.Context, req APIFulfilmentRequest) (*APIFulfilmentResult, error)
}

// ProductRouting configures product-level routing.
type ProductRouting struct {
	// Policies is required. If it is nil, every provisioning request is
	// refused (fail closed), because enrolment cannot be determined.
	Policies fulfilmentroute.Repository
	// Items verifies that the product belongs to the order. Required for
	// enrolled brands.
	Items OrderItemLookup
	// API fulfils API-routed products. Nil: they cannot be started.
	API APIFulfilmentClient
}

// WithProductRouting attaches product-level routing to a usecase built by
// NewProvisioningUsecase or NewProvisioningUsecaseWithManualFulfilment. It
// returns the same usecase.
func WithProductRouting(u ProvisioningUsecase, r ProductRouting) ProvisioningUsecase {
	if pu, ok := u.(*provisioningUsecase); ok {
		pu.routing = &r
	}
	return u
}

// routeDecision is the server-side route for a new record.
type routeDecision struct {
	route, supplier, policyID, brandID string
}

func brandRestricted(brandID string) bool { return brandID != "" && brandID != zeroBrand }

// resolveRoute decides the route of a new provisioning record. It returns nil
// when the order's brand is not enrolled, in which case the caller's route is
// used as before. Call it inside the create transaction, after
// validateOrderParties.
func (u *provisioningUsecase) resolveRoute(ctx context.Context, tenantID, callerBrand, orderID, productID, route, supplier string) (*routeDecision, error) {
	if u.routing == nil {
		return nil, nil
	}
	r := u.routing
	if r.Policies == nil {
		return nil, fulfilmentroute.ErrRoutingUnavailable
	}
	o, err := u.orders.GetByID(ctx, tenantID, orderID)
	if err != nil {
		return nil, err
	}
	if o == nil {
		return nil, ErrOrderNotFound
	}
	orderBrand := o.BrandID
	enrolled, err := r.Policies.IsEnrolled(ctx, tenantID, orderBrand)
	if err != nil {
		return nil, errors.Join(fulfilmentroute.ErrRoutingUnavailable, err)
	}
	// A brand-scoped caller may not provision another brand's order where
	// either brand is enrolled: it would otherwise apply one brand's product
	// routes, or escape its own. The order is reported as not found, as for
	// another tenant's.
	if brandRestricted(callerBrand) && !strings.EqualFold(callerBrand, orderBrand) {
		callerEnrolled, err := r.Policies.IsEnrolled(ctx, tenantID, callerBrand)
		if err != nil {
			return nil, errors.Join(fulfilmentroute.ErrRoutingUnavailable, err)
		}
		if enrolled || callerEnrolled {
			return nil, ErrOrderNotFound
		}
	}
	if !enrolled {
		return nil, nil
	}

	if strings.TrimSpace(productID) == "" {
		return nil, fulfilmentroute.ErrProductRequired
	}
	if r.Items == nil {
		return nil, fulfilmentroute.ErrRoutingUnavailable
	}
	items, err := r.Items.ListByOrder(ctx, tenantID, orderID)
	if err != nil {
		return nil, errors.Join(fulfilmentroute.ErrRoutingUnavailable, err)
	}
	onOrder := false
	for _, it := range items {
		if it != nil && strings.EqualFold(it.ProductID, productID) {
			onOrder = true
			break
		}
	}
	if !onOrder {
		return nil, fulfilmentroute.ErrProductNotOnOrder
	}

	pol, err := r.Policies.GetActive(ctx, tenantID, orderBrand, productID)
	if err != nil {
		return nil, errors.Join(fulfilmentroute.ErrRoutingUnavailable, err)
	}
	if pol == nil {
		return nil, fulfilmentroute.ErrProductNotClassified
	}
	if err := checkPolicy(pol, tenantID, orderBrand, productID); err != nil {
		return nil, err
	}
	if route != "" && route != pol.FulfilmentRoute {
		return nil, fulfilmentroute.ErrRoutingConflict
	}
	if supplier != "" && supplier != pol.SupplierCode {
		return nil, fulfilmentroute.ErrRoutingConflict
	}
	if pol.FulfilmentRoute == provisioning.RouteManual && !u.manualConfigured() {
		return nil, manualtask.ErrManualQueueUnavailable
	}
	return &routeDecision{route: pol.FulfilmentRoute, supplier: pol.SupplierCode, policyID: pol.PolicyID, brandID: orderBrand}, nil
}

// checkPolicy refuses a policy the service cannot act on. The database
// enforces the same rules; this guards against any other Repository.
func checkPolicy(p *fulfilmentroute.Policy, tenantID, brandID, productID string) error {
	invalid := func(why string) error { return fmt.Errorf("%w: %s", fulfilmentroute.ErrInvalidPolicy, why) }
	switch {
	case p.PolicyID == "":
		return invalid("no policy id")
	case !strings.EqualFold(p.TenantID, tenantID), !strings.EqualFold(p.BrandID, brandID), !strings.EqualFold(p.ProductID, productID):
		return invalid("policy does not belong to this tenant, brand and product")
	case p.Status != fulfilmentroute.StatusActive:
		return invalid("policy is not active")
	case p.SupplierCode != "" && !provisioning.ValidSupplierCode(p.SupplierCode):
		return invalid("malformed supplier code")
	}
	switch p.FulfilmentRoute {
	case provisioning.RouteAPI:
		if p.ManualTaskType != "" {
			return invalid("an API route has no manual task type")
		}
	case provisioning.RouteManual:
		if p.SupplierCode == "" {
			return invalid("a MANUAL route needs a supplier code")
		}
		// The manual queue supports MOBILE_ACTIVATION only (migration 000005).
		if p.ManualTaskType != manualtask.TypeMobileActivation {
			return invalid(fmt.Sprintf("manual task type %q is not supported by the manual queue", p.ManualTaskType))
		}
	default:
		return invalid(fmt.Sprintf("unknown route %q", p.FulfilmentRoute))
	}
	return nil
}

// startAPIFulfilment starts a policy-routed API record. The record changes
// only after the client returns a usable provider response: ACCEPTED moves it
// to IN_PROGRESS, COMPLETED moves it to ACTIVATED. On any error nothing is
// written, and a retry sends the same idempotency key.
func (u *provisioningUsecase) startAPIFulfilment(ctx context.Context, tenantID string, p *provisioning.ProvisioningRecord) error {
	if p.Status != provisioning.StatusPending {
		probe := *p
		_, err := probe.Start(p.CorrelationID, actorOf(ctx))
		return err
	}
	if u.routing == nil || u.routing.API == nil {
		return ErrAPIFulfilmentUnavailable
	}
	if u.orders == nil {
		return ErrNoOrderLookup
	}
	o, err := u.orders.GetByID(ctx, tenantID, p.OrderID)
	if err != nil {
		return err
	}
	if o == nil {
		return ErrOrderNotFound
	}
	if o.Status != order.StatusProvisioning {
		return fmt.Errorf("%w (it is %s)", manualtaskuc.ErrOrderNotProvisioning, o.Status)
	}

	res, err := u.routing.API.Fulfil(ctx, APIFulfilmentRequest{
		IdempotencyKey: p.ProvisioningID,
		TenantID:       p.TenantID, BrandID: p.BrandID, OrderID: p.OrderID,
		ProvisioningID: p.ProvisioningID, ProductID: p.ProductID,
		SupplierCode: p.SupplierCode, RoutingPolicyID: p.RoutingPolicyID,
		CorrelationID: p.CorrelationID,
	})
	if err != nil {
		if errors.Is(err, ErrAPIFulfilmentUnavailable) {
			return ErrAPIFulfilmentUnavailable
		}
		return errors.Join(ErrAPIFulfilmentFailed, err)
	}
	if res == nil || strings.TrimSpace(res.SupplierReference) == "" ||
		(res.Outcome != APIOutcomeAccepted && res.Outcome != APIOutcomeCompleted) {
		return ErrAPIFulfilmentFailed
	}

	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		if u.orderLocker != nil {
			lo, err := u.orderLocker.GetByIDForUpdate(ctx, tenantID, p.OrderID)
			if err != nil {
				return err
			}
			if lo == nil {
				return ErrOrderNotFound
			}
			if lo.Status != order.StatusProvisioning {
				return fmt.Errorf("%w (it is %s)", manualtaskuc.ErrOrderNotProvisioning, lo.Status)
			}
		}
		cur, err := u.provRepo.GetByIDForUpdate(ctx, tenantID, p.ProvisioningID)
		if err != nil {
			return err
		}
		if cur == nil {
			return errors.New("provisioning record not found")
		}
		if !cur.IsPolicyRouted() || cur.IsManual() {
			return ErrAPIFulfilmentFailed
		}
		cur.ProviderRef = res.SupplierReference
		started, err := cur.Start(cur.CorrelationID, actorOf(ctx))
		if err != nil {
			return err
		}
		if err := u.saveTransition(ctx, cur, started); err != nil {
			return err
		}
		if res.Outcome != APIOutcomeCompleted {
			return nil
		}
		activated, err := cur.Activate(res.SupplierReference, res.NetworkIdentity, cur.CorrelationID, "", actorOf(ctx))
		if err != nil {
			return err
		}
		return u.saveTransition(ctx, cur, activated)
	})
}

// APIFulfilmentRecorder applies to a policy-routed API provisioning record a
// provider outcome its caller established from authoritative evidence — for a
// mobile SIM activation, the Integration Ecosystem's activation status read —
// rather than from a write's own answer. Used by the retail order activation
// saga, which owns the provider call and its confirmation.
type APIFulfilmentRecorder interface {
	// RecordAPIFulfilment is idempotent: ACCEPTED starts a PENDING record and
	// leaves a started one as it is; COMPLETED also activates it, and leaves an
	// ACTIVATED one as it is. COMPLETED needs a SupplierReference.
	RecordAPIFulfilment(ctx context.Context, tenantID, provisioningID string, res APIFulfilmentResult) error
}

// AsAPIFulfilmentRecorder returns the recorder of a usecase built by this
// package.
func AsAPIFulfilmentRecorder(u ProvisioningUsecase) (APIFulfilmentRecorder, bool) {
	pu, ok := u.(*provisioningUsecase)
	return pu, ok
}

func (u *provisioningUsecase) RecordAPIFulfilment(ctx context.Context, tenantID, provisioningID string, res APIFulfilmentResult) error {
	if res.Outcome != APIOutcomeAccepted && res.Outcome != APIOutcomeCompleted {
		return ErrAPIFulfilmentFailed
	}
	if res.Outcome == APIOutcomeCompleted && strings.TrimSpace(res.SupplierReference) == "" {
		return ErrAPIFulfilmentFailed
	}
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		cur, err := u.provRepo.GetByIDForUpdate(ctx, tenantID, provisioningID)
		if err != nil {
			return err
		}
		if cur == nil {
			return errors.New("provisioning record not found")
		}
		if !cur.IsPolicyRouted() || cur.IsManual() {
			return ErrAPIFulfilmentFailed
		}
		if cur.Status == provisioning.StatusPending {
			if res.SupplierReference != "" {
				cur.ProviderRef = res.SupplierReference
			}
			started, err := cur.Start(cur.CorrelationID, actorOf(ctx))
			if err != nil {
				return err
			}
			if err := u.saveTransition(ctx, cur, started); err != nil {
				return err
			}
		}
		if res.Outcome != APIOutcomeCompleted || cur.Status != provisioning.StatusInProgress {
			return nil
		}
		activated, err := cur.Activate(res.SupplierReference, res.NetworkIdentity, cur.CorrelationID, "", actorOf(ctx))
		if err != nil {
			return err
		}
		return u.saveTransition(ctx, cur, activated)
	})
}

// saveTransition persists one transition of p and its outbox event.
func (u *provisioningUsecase) saveTransition(ctx context.Context, p *provisioning.ProvisioningRecord, event *provisioning.ProvisioningEvent) error {
	if err := u.provRepo.Update(ctx, p); err != nil {
		return err
	}
	payload, _ := json.Marshal(event)
	return u.outboxRepo.Create(ctx, &outbox.Outbox{
		AggregateType: "ProvisioningRecord", AggregateID: p.ProvisioningID,
		EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
	})
}
