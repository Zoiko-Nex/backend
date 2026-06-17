package provisioning

import (
	"context"
	"encoding/json"
	"errors"

	"zoikonex/order-management-provisioning/internal/domain/outbox"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	"zoikonex/order-management-provisioning/internal/domain/sim"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
)

// ucActor identifies the provisioning usecase as the source/actor when no
// end-user subject is propagated. defaultResidencyRegion mirrors the migration
// default; ZN-ADR-007 requires production to resolve residency from tenant config.
const (
	ucActor                = "provisioning-usecase"
	defaultResidencyRegion = "us-east-1"
)

type ProvisioningUsecase interface {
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

	AssignSIM(ctx context.Context, tenantID, simID, customerID, accountID, subscriberID, orderID string) error

	ActivateSIM(ctx context.Context, tenantID, simID, msisdn string) error

	SuspendSIM(ctx context.Context, tenantID, simID, reason string) error

	ReactivateSIM(ctx context.Context, tenantID, simID string) error

	TerminateSIM(ctx context.Context, tenantID, simID, reason string) error

	ReplaceSIM(ctx context.Context, tenantID, simID, reason string) error
}

type provisioningUsecase struct {
	provRepo   provisioning.ProvisioningRepository
	simRepo    sim.SIMRepository
	outboxRepo outbox.OutboxRepository
	txManager  pgstore.TxManager
}

func NewProvisioningUsecase(
	provRepo provisioning.ProvisioningRepository,
	simRepo sim.SIMRepository,
	outboxRepo outbox.OutboxRepository,
	txManager pgstore.TxManager,
) ProvisioningUsecase {
	return &provisioningUsecase{
		provRepo:   provRepo,
		simRepo:    simRepo,
		outboxRepo: outboxRepo,
		txManager:  txManager,
	}
}

func (u *provisioningUsecase) CreateProvisioningRecord(ctx context.Context,
	id, orderID, tenantID, brandID, customerID, accountID, subscriberID,
	productID, networkIdentity, serviceType, jurisdictionCode,
	correlationID, traceID string,
) (*provisioning.ProvisioningRecord, error) {
	var created *provisioning.ProvisioningRecord
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		p := &provisioning.ProvisioningRecord{}
		// Domain Create also takes data residency and audit/causation fields:
		// residency defaults to the migration default (production resolves from
		// tenant config), correlation id seeds the causation id, actor is this usecase.
		event, err := p.Create(
			id, orderID, tenantID, brandID, customerID, accountID, subscriberID,
			productID, networkIdentity, serviceType, jurisdictionCode, defaultResidencyRegion,
			correlationID, correlationID, traceID, ucActor, ucActor,
		)
		if err != nil {
			return err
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

func (u *provisioningUsecase) StartProvisioning(ctx context.Context, tenantID, provisioningID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := u.provRepo.GetByID(ctx, tenantID, provisioningID)
		if err != nil {
			return err
		}
		if p == nil {
			return errors.New("provisioning record not found")
		}
		event, err := p.Start(p.CorrelationID, ucActor)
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

func (u *provisioningUsecase) ActivateProvisioning(ctx context.Context, tenantID, provisioningID, providerRef, networkIdentity string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := u.provRepo.GetByID(ctx, tenantID, provisioningID)
		if err != nil {
			return err
		}
		if p == nil {
			return errors.New("provisioning record not found")
		}
		event, err := p.Activate(providerRef, networkIdentity, p.CorrelationID, "", ucActor)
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
		event, err := p.Suspend(reason, p.CorrelationID, ucActor)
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
		event, err := p.Reactivate(p.CorrelationID, ucActor)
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
		event, err := p.Deactivate(reason, p.CorrelationID, "", ucActor)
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
		event, err := p.Fail(reason, p.CorrelationID, ucActor)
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
			jurisdictionCode, defaultResidencyRegion, correlationID, correlationID, traceID, ucActor, ucActor)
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

func (u *provisioningUsecase) AssignSIM(ctx context.Context, tenantID, simID, customerID, accountID, subscriberID, orderID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		s, err := u.simRepo.GetByID(ctx, tenantID, simID)
		if err != nil {
			return err
		}
		if s == nil {
			return errors.New("sim not found")
		}
		event, err := s.Assign(customerID, accountID, subscriberID, orderID, s.CorrelationID, ucActor)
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
		event, err := s.Activate(msisdn, s.CorrelationID, "", ucActor)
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
		event, err := s.Suspend(reason, s.CorrelationID, ucActor)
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
		event, err := s.Reactivate(s.CorrelationID, ucActor)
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
		event, err := s.Terminate(reason, s.CorrelationID, "", ucActor)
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
		event, err := s.Replace(reason, s.CorrelationID, "", ucActor)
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
