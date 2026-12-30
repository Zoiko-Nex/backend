package provisioning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"zoikonex/order-management-provisioning/internal/catalogue"
	"zoikonex/order-management-provisioning/internal/domain/manualtask"
	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	"zoikonex/order-management-provisioning/internal/domain/sim"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	manualtaskuc "zoikonex/order-management-provisioning/internal/usecase/manualtask"
)

// ucActor identifies the provisioning usecase as the source/actor when no
// end-user subject is propagated. defaultResidencyRegion mirrors the migration
// default; ZN-ADR-007 requires production to resolve residency from tenant config.
const (
	ucActor                = "provisioning-usecase"
	defaultResidencyRegion = "us-east-1"
)

// actorOf returns the verified subject the transport bound to ctx (the JWT
// "sub"), which is recorded as created_by/updated_by. ucActor is used only when
// no subject is present, i.e. a system-initiated call with no end user.
func actorOf(ctx context.Context) string {
	if a := pgstore.GetActorID(ctx); a != "" {
		return a
	}
	return ucActor
}

var (
	// ErrOrderNotFound is returned when the order a provisioning record would
	// reference does not exist for the caller's tenant. Another tenant's order is
	// deliberately indistinguishable from a missing one.
	ErrOrderNotFound = errors.New("order not found")
	// ErrMissingTenant is returned when no tenant identity reached the usecase.
	ErrMissingTenant = errors.New("tenant identity is required")
	// ErrNoOrderLookup is returned when the usecase was built without an order
	// lookup. Order ownership cannot then be verified, so the write is refused.
	ErrNoOrderLookup = errors.New("order ownership cannot be verified: no order lookup configured")
	// ErrOrderPartyMismatch is returned when the customer or account supplied for
	// provisioning is not the one recorded on the tenant-verified order. Within
	// OMP that order is the only record of which customer/account it serves; the
	// customer/account records themselves are owned by customer-account.
	ErrOrderPartyMismatch = errors.New("customer_id/account_id do not match the order")
	// ErrNoSubscriberOwnershipLookup is returned when subscriber ownership cannot
	// be established because OMP has no configured authoritative lookup.
	ErrNoSubscriberOwnershipLookup = errors.New("subscriber ownership cannot be verified: no subscriber lookup configured")
	// ErrSubscriberOrderMismatch is returned when the subscriber is not the one
	// recorded on the tenant-scoped order.
	ErrSubscriberOrderMismatch = errors.New("subscriber_id does not match the order")
	// ErrSubscriberNotOwned is returned when the authoritative source rejects
	// the subscriber/customer/account/tenant relationship.
	ErrSubscriberNotOwned = errors.New("subscriber is not owned by the tenant and order parties")
	// ErrSIMAssignmentRequiresOrder is returned when a SIM assignment names no
	// order. The assigned customer, account and subscriber are validated against
	// the order, so without one they cannot be checked.
	ErrSIMAssignmentRequiresOrder = errors.New("order_id is required to assign a SIM")
)

// OrderLookup loads an order scoped to a tenant. order.OrderRepository satisfies
// it. GetByID returns (nil, nil) when the order is not that tenant's.
type OrderLookup interface {
	GetByID(ctx context.Context, tenantID, orderID string) (*order.Order, error)
}

// SubscriberOwnershipLookup must consult the service that owns subscriber data.
// It proves the subscriber belongs to tenantID and is associated with the given
// customer and account. OMP intentionally has no implementation until that
// owner exposes a supported contract.
type SubscriberOwnershipLookup interface {
	ValidateSubscriberOwnership(ctx context.Context, tenantID, subscriberID, customerID, accountID string) error
}

// OrderLocker loads an order under a row lock (order.OrderRepository).
type OrderLocker interface {
	GetByIDForUpdate(ctx context.Context, tenantID, orderID string) (*order.Order, error)
}

type ProvisioningUsecase interface {
	// CreateProvisioningRecordWithRoute is CreateProvisioningRecord with an
	// explicit fulfilment route (provisioning.RouteAPI or RouteManual) and
	// supplier code. An empty route is API, today's behaviour. A MANUAL record
	// is fulfilled through the manual queue: starting it opens a manual task,
	// and the generic ACTIVATE refuses it.
	CreateProvisioningRecordWithRoute(ctx context.Context,
		fulfilmentRoute, supplierCode string,
		id, orderID, tenantID, brandID, customerID, accountID, subscriberID,
		productID, networkIdentity, serviceType, jurisdictionCode,
		correlationID, traceID string,
	) (*provisioning.ProvisioningRecord, error)

	// CreateProvisioningRecord creates a record for an order owned by tenantID.
	// It returns ErrOrderNotFound, and writes nothing, if the order is not that
	// tenant's.
	CreateProvisioningRecord(ctx context.Context,
		id, orderID, tenantID, brandID, customerID, accountID, subscriberID,
		productID, networkIdentity, serviceType, jurisdictionCode,
		correlationID, traceID string,
	) (*provisioning.ProvisioningRecord, error)

	GetProvisioningRecord(ctx context.Context, tenantID, provisioningID string) (*provisioning.ProvisioningRecord, error)

	GetProvisioningByOrder(ctx context.Context, tenantID, orderID string) (*provisioning.ProvisioningRecord, error)

	ListProvisioningByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*provisioning.ProvisioningRecord, error)

	StartProvisioning(ctx context.Context, tenantID, provisioningID string) error

	ActivateProvisioning(ctx context.Context, tenantID, provisioningID, providerRef, networkIdentity string) error

	SuspendProvisioning(ctx context.Context, tenantID, provisioningID, reason string) error

	ReactivateProvisioning(ctx context.Context, tenantID, provisioningID string) error

	DeactivateProvisioning(ctx context.Context, tenantID, provisioningID, reason string) error

	FailProvisioning(ctx context.Context, tenantID, provisioningID, reason string) error

	AddSIMToInventory(ctx context.Context,
		simID, tenantID, brandID, iccid, eid, imsi, msisdn, simType,
		jurisdictionCode, correlationID, traceID string,
	) (*sim.SIMRecord, error)

	GetSIM(ctx context.Context, tenantID, simID string) (*sim.SIMRecord, error)

	GetSIMByICCID(ctx context.Context, tenantID, iccid string) (*sim.SIMRecord, error)

	ListSIMsByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*sim.SIMRecord, error)

	// Holders answers whose SIM, line or order it is (see sim.SIMRepository).
	Holders(ctx context.Context, tenantID, by, value string) ([]string, error)

	AssignSIM(ctx context.Context, tenantID, simID, customerID, accountID, subscriberID, orderID string) error

	ActivateSIM(ctx context.Context, tenantID, simID, msisdn string) error

	SuspendSIM(ctx context.Context, tenantID, simID, reason string) error

	ReactivateSIM(ctx context.Context, tenantID, simID string) error

	TerminateSIM(ctx context.Context, tenantID, simID, reason string) error

	ReplaceSIM(ctx context.Context, tenantID, simID, reason string) error
}

type provisioningUsecase struct {
	provRepo    provisioning.ProvisioningRepository
	simRepo     sim.SIMRepository
	outboxRepo  outbox.OutboxRepository
	txManager   pgstore.TxManager
	orders      OrderLookup
	subscribers SubscriberOwnershipLookup
	// manual and orderLocker are set together by
	// NewProvisioningUsecaseWithManualFulfilment (issue #68). Without them a
	// MANUAL record cannot be created, started or failed (fail closed,
	// manualtask.ErrManualQueueUnavailable); API records are unaffected.
	manual      *manualtaskuc.Store
	orderLocker OrderLocker
	// routing is product-level fulfilment routing (issue #70), attached with
	// WithProductRouting. Nil: every brand keeps the caller-selected route.
	routing *ProductRouting
	// sellability asks the catalogue whether the record's product may be
	// provisioned (issue #226), attached with WithSellability. Nil refuses
	// every record that names a product.
	sellability catalogue.SellabilityChecker
}

// WithSellability attaches the catalogue sellability check. Without it a
// provisioning record naming a product is refused
// (catalogue.ErrSellabilityUnavailable).
func WithSellability(u ProvisioningUsecase, c catalogue.SellabilityChecker) ProvisioningUsecase {
	if pu, ok := u.(*provisioningUsecase); ok {
		pu.sellability = c
	}
	return u
}

// NewProvisioningUsecaseWithManualFulfilment is NewProvisioningUsecase with the
// manual fulfilment queue attached. orders is used both for the ownership
// lookup and to lock the order while a manual task is opened or cancelled.
func NewProvisioningUsecaseWithManualFulfilment(
	manual manualtaskuc.Store,
	provRepo provisioning.ProvisioningRepository,
	simRepo sim.SIMRepository,
	outboxRepo outbox.OutboxRepository,
	txManager pgstore.TxManager,
	orders order.OrderRepository,
	subscriberLookups ...SubscriberOwnershipLookup,
) ProvisioningUsecase {
	u := NewProvisioningUsecase(provRepo, simRepo, outboxRepo, txManager, orders, subscriberLookups...).(*provisioningUsecase)
	u.manual = &manual
	u.orderLocker = orders
	return u
}

func (u *provisioningUsecase) manualConfigured() bool { return u.manual != nil && u.orderLocker != nil }

// NewProvisioningUsecase builds the usecase. orders verifies order ownership on
// CreateProvisioningRecord and AssignSIM. If it is nil, those methods refuse
// every call (ErrNoOrderLookup) rather than skip the check.
func NewProvisioningUsecase(
	provRepo provisioning.ProvisioningRepository,
	simRepo sim.SIMRepository,
	outboxRepo outbox.OutboxRepository,
	txManager pgstore.TxManager,
	orders OrderLookup,
	subscriberLookups ...SubscriberOwnershipLookup,
) ProvisioningUsecase {
	u := &provisioningUsecase{
		provRepo:   provRepo,
		simRepo:    simRepo,
		outboxRepo: outboxRepo,
		txManager:  txManager,
		orders:     orders,
	}
	if len(subscriberLookups) > 0 {
		u.subscribers = subscriberLookups[0]
	}
	return u
}

// validateOrderParties is the single ownership rule for anything that attaches
// customer, account and subscriber references to an order (provisioning records
// and SIM assignments). Call it inside the write's transaction, before anything
// is persisted. u.orders must be non-nil.
//
//   - The order must exist for tenantID. Another tenant's order is
//     ErrOrderNotFound, indistinguishable from a missing one.
//   - customerID and accountID must be the order's (ErrOrderPartyMismatch).
//     CreateOrder validated the order's customer and account against
//     customer-account (customeraccount.OwnershipValidator), so this binds the
//     request to verified parties. Orders created before that validation existed
//     were not checked.
//   - subscriberID must be the order's (ErrSubscriberOrderMismatch). A non-empty
//     subscriber must also pass the authoritative SubscriberOwnershipLookup. None
//     is configured today, so it fails closed (ErrNoSubscriberOwnershipLookup).
//
// IDs are compared case-insensitively because they are UUIDs.
func (u *provisioningUsecase) validateOrderParties(ctx context.Context, tenantID, orderID, customerID, accountID, subscriberID string) error {
	o, err := u.orders.GetByID(ctx, tenantID, orderID)
	if err != nil {
		return err
	}
	if o == nil {
		return ErrOrderNotFound
	}
	if !strings.EqualFold(customerID, o.CustomerID) || !strings.EqualFold(accountID, o.AccountID) {
		return ErrOrderPartyMismatch
	}
	if !strings.EqualFold(subscriberID, o.SubscriberID) {
		return ErrSubscriberOrderMismatch
	}
	if subscriberID != "" {
		if u.subscribers == nil {
			return ErrNoSubscriberOwnershipLookup
		}
		if err := u.subscribers.ValidateSubscriberOwnership(ctx, tenantID, subscriberID, customerID, accountID); err != nil {
			if errors.Is(err, ErrSubscriberNotOwned) {
				return err
			}
			return errors.Join(ErrNoSubscriberOwnershipLookup, err)
		}
	}
	return nil
}

func (u *provisioningUsecase) CreateProvisioningRecord(ctx context.Context,
	id, orderID, tenantID, brandID, customerID, accountID, subscriberID,
	productID, networkIdentity, serviceType, jurisdictionCode,
	correlationID, traceID string,
) (*provisioning.ProvisioningRecord, error) {
	return u.CreateProvisioningRecordWithRoute(ctx, "", "",
		id, orderID, tenantID, brandID, customerID, accountID, subscriberID,
		productID, networkIdentity, serviceType, jurisdictionCode,
		correlationID, traceID)
}

func (u *provisioningUsecase) CreateProvisioningRecordWithRoute(ctx context.Context,
	fulfilmentRoute, supplierCode string,
	id, orderID, tenantID, brandID, customerID, accountID, subscriberID,
	productID, networkIdentity, serviceType, jurisdictionCode,
	correlationID, traceID string,
) (*provisioning.ProvisioningRecord, error) {
	if fulfilmentRoute == provisioning.RouteManual && !u.manualConfigured() {
		return nil, manualtask.ErrManualQueueUnavailable
	}
	if tenantID == "" {
		return nil, ErrMissingTenant
	}
	if u.orders == nil {
		return nil, ErrNoOrderLookup
	}
	// Issue #226: a product is provisioned only when the catalogue says it is
	// sellable, whatever product id the caller supplies. Asked before the
	// transaction. A record naming no product has nothing to provision from
	// the catalogue and is unaffected.
	if productID != "" {
		if err := catalogue.Check(ctx, u.sellability, tenantID, productID); err != nil {
			return nil, err
		}
	}
	var created *provisioning.ProvisioningRecord
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		var decision *routeDecision
		// An empty order id is left to domain validation (ErrMissingOrderID).
		if orderID != "" {
			if err := u.validateOrderParties(ctx, tenantID, orderID, customerID, accountID, subscriberID); err != nil {
				return err
			}
			// Issue #70: for an enrolled brand the route comes from the
			// product's registered policy, not from the caller.
			var err error
			if decision, err = u.resolveRoute(ctx, tenantID, brandID, orderID, productID, fulfilmentRoute, supplierCode); err != nil {
				return err
			}
		}
		if decision != nil {
			fulfilmentRoute, supplierCode, brandID = decision.route, decision.supplier, decision.brandID
		}
		p := &provisioning.ProvisioningRecord{}
		// Domain Create also takes data residency and audit/causation fields:
		// residency defaults to the migration default (production resolves from
		// tenant config), correlation id seeds the causation id, actor is this usecase.
		event, err := p.Create(
			id, orderID, tenantID, brandID, customerID, accountID, subscriberID,
			productID, networkIdentity, serviceType, jurisdictionCode, defaultResidencyRegion,
			correlationID, correlationID, traceID, ucActor, actorOf(ctx),
		)
		if err != nil {
			return err
		}
		// Explicit route, chosen by the caller and validated here. Never
		// inferred from provider errors or a missing connector.
		if err := p.SetFulfilmentRoute(fulfilmentRoute, supplierCode); err != nil {
			return err
		}
		if decision != nil {
			p.RoutingPolicyID = decision.policyID
		}
		if err := u.provRepo.Create(ctx, p); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		if err := u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "ProvisioningRecord", AggregateID: p.ProvisioningID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		}); err != nil {
			return err
		}
		created = p
		return nil
	})
	return created, err
}

func (u *provisioningUsecase) GetProvisioningRecord(ctx context.Context, tenantID, provisioningID string) (*provisioning.ProvisioningRecord, error) {
	return u.provRepo.GetByID(ctx, tenantID, provisioningID)
}

func (u *provisioningUsecase) GetProvisioningByOrder(ctx context.Context, tenantID, orderID string) (*provisioning.ProvisioningRecord, error) {
	return u.provRepo.GetByOrderID(ctx, tenantID, orderID)
}

func (u *provisioningUsecase) ListProvisioningByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*provisioning.ProvisioningRecord, error) {
	return u.provRepo.ListByCustomer(ctx, tenantID, customerID, limit, offset)
}

// StartProvisioning moves a record PENDING → IN_PROGRESS. For a MANUAL record
// it also opens the manual fulfilment task in the same transaction, so a
// MANUAL record is never IN_PROGRESS without a task. The order must be in
// PROVISIONING: completing the task moves it to ACTIVE.
//
// A policy-routed API record (issue #70) is started only from a real provider
// response (startAPIFulfilment); without a configured client it is refused
// and left PENDING.
func (u *provisioningUsecase) StartProvisioning(ctx context.Context, tenantID, provisioningID string) error {
	if p, err := u.provRepo.GetByID(ctx, tenantID, provisioningID); err == nil && p != nil && p.IsPolicyRouted() && !p.IsManual() {
		return u.startAPIFulfilment(ctx, tenantID, p)
	}
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := u.provRepo.GetByID(ctx, tenantID, provisioningID)
		if err != nil {
			return err
		}
		if p == nil {
			return errors.New("provisioning record not found")
		}
		var o *order.Order
		if p.IsManual() {
			if !u.manualConfigured() {
				return manualtask.ErrManualQueueUnavailable
			}
			// Lock order: order, then provisioning record (see usecase/manualtask).
			if o, err = u.orderLocker.GetByIDForUpdate(ctx, tenantID, p.OrderID); err != nil {
				return err
			}
			if o == nil {
				return ErrOrderNotFound
			}
			if o.Status != order.StatusProvisioning {
				return fmt.Errorf("%w (it is %s)", manualtaskuc.ErrOrderNotProvisioning, o.Status)
			}
			if p, err = u.provRepo.GetByIDForUpdate(ctx, tenantID, provisioningID); err != nil {
				return err
			}
			if p == nil {
				return errors.New("provisioning record not found")
			}
		}
		event, err := p.Start(p.CorrelationID, actorOf(ctx))
		if err != nil {
			return err
		}
		if err := u.provRepo.Update(ctx, p); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		if err := u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "ProvisioningRecord", AggregateID: p.ProvisioningID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		}); err != nil {
			return err
		}
		if p.IsManual() {
			if _, err := u.manual.OpenTask(ctx, p, o, actorOf(ctx), time.Now().UTC()); err != nil {
				return err
			}
		}
		return nil
	})
}

func (u *provisioningUsecase) ActivateProvisioning(ctx context.Context, tenantID, provisioningID, providerRef, networkIdentity string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := u.provRepo.GetByID(ctx, tenantID, provisioningID)
		if err != nil {
			return err
		}
		if p == nil {
			return errors.New("provisioning record not found")
		}
		// A MANUAL record is activated only by completing its manual task, which
		// records the operator and evidence. The generic path would bypass both.
		if p.IsManual() {
			return manualtask.ErrManualFulfilmentRequired
		}
		// A policy-routed API record is activated only by a confirmed adapter
		// response (issue #70), never from a caller-supplied provider_ref.
		if p.IsPolicyRouted() {
			return ErrAPIFulfilmentRequired
		}
		event, err := p.Activate(providerRef, networkIdentity, p.CorrelationID, "", actorOf(ctx))
		if err != nil {
			return err
		}
		if err := u.provRepo.Update(ctx, p); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "ProvisioningRecord", AggregateID: p.ProvisioningID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *provisioningUsecase) SuspendProvisioning(ctx context.Context, tenantID, provisioningID, reason string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := u.provRepo.GetByID(ctx, tenantID, provisioningID)
		if err != nil {
			return err
		}
		if p == nil {
			return errors.New("provisioning record not found")
		}
		event, err := p.Suspend(reason, p.CorrelationID, actorOf(ctx))
		if err != nil {
			return err
		}
		if err := u.provRepo.Update(ctx, p); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "ProvisioningRecord", AggregateID: p.ProvisioningID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *provisioningUsecase) ReactivateProvisioning(ctx context.Context, tenantID, provisioningID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := u.provRepo.GetByID(ctx, tenantID, provisioningID)
		if err != nil {
			return err
		}
		if p == nil {
			return errors.New("provisioning record not found")
		}
		event, err := p.Reactivate(p.CorrelationID, actorOf(ctx))
		if err != nil {
			return err
		}
		if err := u.provRepo.Update(ctx, p); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "ProvisioningRecord", AggregateID: p.ProvisioningID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *provisioningUsecase) DeactivateProvisioning(ctx context.Context, tenantID, provisioningID, reason string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := u.provRepo.GetByID(ctx, tenantID, provisioningID)
		if err != nil {
			return err
		}
		if p == nil {
			return errors.New("provisioning record not found")
		}
		event, err := p.Deactivate(reason, p.CorrelationID, "", actorOf(ctx))
		if err != nil {
			return err
		}
		if err := u.provRepo.Update(ctx, p); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "ProvisioningRecord", AggregateID: p.ProvisioningID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *provisioningUsecase) FailProvisioning(ctx context.Context, tenantID, provisioningID, reason string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := u.provRepo.GetByID(ctx, tenantID, provisioningID)
		if err != nil {
			return err
		}
		if p == nil {
			return errors.New("provisioning record not found")
		}
		if p.IsManual() {
			// Lock order: order → open task → provisioning record. The open task
			// is cancelled first so it cannot be completed after the record fails.
			if !u.manualConfigured() {
				return manualtask.ErrManualQueueUnavailable
			}
			if _, err := u.orderLocker.GetByIDForUpdate(ctx, tenantID, p.OrderID); err != nil {
				return err
			}
			open, err := u.manual.Tasks.ListOpenByProvisioningForUpdate(ctx, tenantID, provisioningID)
			if err != nil {
				return err
			}
			if err := u.manual.CancelOpen(ctx, open, actorOf(ctx), "provisioning failed: "+reason, time.Now().UTC()); err != nil {
				return err
			}
			if p, err = u.provRepo.GetByIDForUpdate(ctx, tenantID, provisioningID); err != nil {
				return err
			}
			if p == nil {
				return errors.New("provisioning record not found")
			}
		}
		event, err := p.Fail(reason, p.CorrelationID, actorOf(ctx))
		if err != nil {
			return err
		}
		if err := u.provRepo.Update(ctx, p); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "ProvisioningRecord", AggregateID: p.ProvisioningID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *provisioningUsecase) AddSIMToInventory(ctx context.Context,
	simID, tenantID, brandID, iccid, eid, imsi, msisdn, simType,
	jurisdictionCode, correlationID, traceID string,
) (*sim.SIMRecord, error) {
	var created *sim.SIMRecord
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		s := &sim.SIMRecord{}
		event, err := s.AddToInventory(simID, tenantID, brandID, iccid, eid, imsi, msisdn, simType,
			jurisdictionCode, defaultResidencyRegion, correlationID, correlationID, traceID, ucActor, actorOf(ctx))
		if err != nil {
			return err
		}
		if err := u.simRepo.Create(ctx, s); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		if err := u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "SIM", AggregateID: s.SIMID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		}); err != nil {
			return err
		}
		created = s
		return nil
	})
	return created, err
}

func (u *provisioningUsecase) GetSIM(ctx context.Context, tenantID, simID string) (*sim.SIMRecord, error) {
	return u.simRepo.GetByID(ctx, tenantID, simID)
}

func (u *provisioningUsecase) GetSIMByICCID(ctx context.Context, tenantID, iccid string) (*sim.SIMRecord, error) {
	return u.simRepo.GetByICCID(ctx, tenantID, iccid)
}

func (u *provisioningUsecase) ListSIMsByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*sim.SIMRecord, error) {
	return u.simRepo.ListByCustomer(ctx, tenantID, customerID, limit, offset)
}

func (u *provisioningUsecase) Holders(ctx context.Context, tenantID, by, value string) ([]string, error) {
	value = strings.TrimSpace(value)
	if by == sim.HolderBySIM || by == sim.HolderByPhone {
		value = strings.Map(func(r rune) rune {
			if r < '0' || r > '9' {
				return -1
			}
			return r
		}, value)
	} else if by != sim.HolderByOrder {
		return nil, ErrHolderLookup
	}
	if value == "" || len(value) > 200 {
		return nil, ErrHolderLookup
	}
	return u.simRepo.Holders(ctx, tenantID, by, value)
}

// ErrHolderLookup: what to look for is missing or not known.
var ErrHolderLookup = errors.New("by must be SIM, PHONE or ORDER, with a value")

// AssignSIM binds a tenant's SIM to an order's customer, account and subscriber.
// The SIM must be the tenant's, and the references must pass
// validateOrderParties, the same rule as CreateProvisioningRecord. An order is
// required: without one the customer, account and subscriber could not be
// checked. Nothing is persisted if any check fails.
func (u *provisioningUsecase) AssignSIM(ctx context.Context, tenantID, simID, customerID, accountID, subscriberID, orderID string) error {
	if tenantID == "" {
		return ErrMissingTenant
	}
	if u.orders == nil {
		return ErrNoOrderLookup
	}
	if orderID == "" {
		return ErrSIMAssignmentRequiresOrder
	}
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		s, err := u.simRepo.GetByID(ctx, tenantID, simID)
		if err != nil {
			return err
		}
		if s == nil {
			return errors.New("sim not found")
		}
		if err := u.validateOrderParties(ctx, tenantID, orderID, customerID, accountID, subscriberID); err != nil {
			return err
		}
		event, err := s.Assign(customerID, accountID, subscriberID, orderID, s.CorrelationID, actorOf(ctx))
		if err != nil {
			return err
		}
		if err := u.simRepo.Update(ctx, s); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "SIM", AggregateID: s.SIMID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *provisioningUsecase) ActivateSIM(ctx context.Context, tenantID, simID, msisdn string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		s, err := u.simRepo.GetByID(ctx, tenantID, simID)
		if err != nil {
			return err
		}
		if s == nil {
			return errors.New("sim not found")
		}
		event, err := s.Activate(msisdn, s.CorrelationID, "", actorOf(ctx))
		if err != nil {
			return err
		}
		if err := u.simRepo.Update(ctx, s); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "SIM", AggregateID: s.SIMID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *provisioningUsecase) SuspendSIM(ctx context.Context, tenantID, simID, reason string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		s, err := u.simRepo.GetByID(ctx, tenantID, simID)
		if err != nil {
			return err
		}
		if s == nil {
			return errors.New("sim not found")
		}
		event, err := s.Suspend(reason, s.CorrelationID, actorOf(ctx))
		if err != nil {
			return err
		}
		if err := u.simRepo.Update(ctx, s); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "SIM", AggregateID: s.SIMID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *provisioningUsecase) ReactivateSIM(ctx context.Context, tenantID, simID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		s, err := u.simRepo.GetByID(ctx, tenantID, simID)
		if err != nil {
			return err
		}
		if s == nil {
			return errors.New("sim not found")
		}
		event, err := s.Reactivate(s.CorrelationID, actorOf(ctx))
		if err != nil {
			return err
		}
		if err := u.simRepo.Update(ctx, s); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "SIM", AggregateID: s.SIMID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *provisioningUsecase) TerminateSIM(ctx context.Context, tenantID, simID, reason string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		s, err := u.simRepo.GetByID(ctx, tenantID, simID)
		if err != nil {
			return err
		}
		if s == nil {
			return errors.New("sim not found")
		}
		event, err := s.Terminate(reason, s.CorrelationID, "", actorOf(ctx))
		if err != nil {
			return err
		}
		if err := u.simRepo.Update(ctx, s); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "SIM", AggregateID: s.SIMID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}

func (u *provisioningUsecase) ReplaceSIM(ctx context.Context, tenantID, simID, reason string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		s, err := u.simRepo.GetByID(ctx, tenantID, simID)
		if err != nil {
			return err
		}
		if s == nil {
			return errors.New("sim not found")
		}
		event, err := s.Replace(reason, s.CorrelationID, "", actorOf(ctx))
		if err != nil {
			return err
		}
		if err := u.simRepo.Update(ctx, s); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "SIM", AggregateID: s.SIMID,
			EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING",
		})
	})
}
