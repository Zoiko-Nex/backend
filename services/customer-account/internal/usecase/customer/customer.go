package customer

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"zoikonex/customer-account/internal/domain/customer"
	"zoikonex/customer-account/internal/domain/outbox"
	"zoikonex/customer-account/internal/repository/postgres"
)

// CreateCustomerInput carries everything needed to create a Customer in DRAFT.
type CreateCustomerInput struct {
	ID           string
	PartyID      string
	TenantID     string
	BrandID      string
	CustomerType string
	Segment      string

	DataResidencyRegion string
	JurisdictionCode    string

	CausationID   string
	CorrelationID string
	TraceID       string
	SourceSystem  string
	CreatedBy     string
}

type CustomerUsecase interface {
	CreateCustomer(ctx context.Context, in CreateCustomerInput) (*customer.Customer, error)
	GetCustomer(ctx context.Context, tenantID, customerID string) (*customer.Customer, error)
	ListCustomers(ctx context.Context, tenantID string) ([]customer.Customer, error)
	SubmitForKYC(ctx context.Context, tenantID, customerID, causationID, updatedBy string) error
	ActivateCustomer(ctx context.Context, tenantID, customerID, evidenceID, causationID, updatedBy string) error
	SuspendCustomer(ctx context.Context, tenantID, customerID, reason, causationID, updatedBy string) error
	TerminateCustomer(ctx context.Context, tenantID, customerID, reason, evidenceID, causationID, updatedBy string) error
	EraseCustomer(ctx context.Context, tenantID, customerID, erasureKeyID, evidenceID, causationID, updatedBy string) error
}

type customerUsecase struct {
	repo       customer.CustomerRepository
	outboxRepo outbox.OutboxRepository
	txManager  postgres.TxManager
}

func NewCustomerUsecase(repo customer.CustomerRepository, outboxRepo outbox.OutboxRepository, txManager postgres.TxManager) CustomerUsecase {
	return &customerUsecase{repo: repo, outboxRepo: outboxRepo, txManager: txManager}
}

func (u *customerUsecase) CreateCustomer(ctx context.Context, in CreateCustomerInput) (*customer.Customer, error) {
	var created *customer.Customer
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c := &customer.Customer{}
		event, err := c.Create(
			in.ID, in.PartyID, in.TenantID, in.BrandID, in.CustomerType, in.Segment,
			in.DataResidencyRegion, in.JurisdictionCode,
			in.CausationID, in.CorrelationID, in.TraceID, in.SourceSystem, in.CreatedBy,
		)
		if err != nil {
			return err
		}
		if err := u.repo.Create(ctx, c); err != nil {
			return err
		}
		if err := u.publish(ctx, c.CustomerID, event); err != nil {
			return err
		}
		created = c
		return nil
	})
	return created, err
}

func (u *customerUsecase) GetCustomer(ctx context.Context, tenantID, customerID string) (*customer.Customer, error) {
	c, err := u.repo.GetByID(ctx, tenantID, customerID)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errors.New("customer not found")
	}
	return c, nil
}

func (u *customerUsecase) ListCustomers(ctx context.Context, tenantID string) ([]customer.Customer, error) {
	return u.repo.List(ctx, tenantID)
}

func (u *customerUsecase) SubmitForKYC(ctx context.Context, tenantID, customerID, causationID, updatedBy string) error {
	return u.mutate(ctx, tenantID, customerID, func(c *customer.Customer) (*customer.CustomerEvent, error) {
		return c.SubmitForKYC(causationID, updatedBy)
	})
}

func (u *customerUsecase) ActivateCustomer(ctx context.Context, tenantID, customerID, evidenceID, causationID, updatedBy string) error {
	return u.mutate(ctx, tenantID, customerID, func(c *customer.Customer) (*customer.CustomerEvent, error) {
		return c.Activate(causationID, evidenceID, updatedBy)
	})
}

func (u *customerUsecase) SuspendCustomer(ctx context.Context, tenantID, customerID, reason, causationID, updatedBy string) error {
	return u.mutate(ctx, tenantID, customerID, func(c *customer.Customer) (*customer.CustomerEvent, error) {
		return c.Suspend(reason, causationID, updatedBy)
	})
}

func (u *customerUsecase) TerminateCustomer(ctx context.Context, tenantID, customerID, reason, evidenceID, causationID, updatedBy string) error {
	return u.mutate(ctx, tenantID, customerID, func(c *customer.Customer) (*customer.CustomerEvent, error) {
		return c.Terminate(reason, causationID, evidenceID, updatedBy)
	})
}

func (u *customerUsecase) EraseCustomer(ctx context.Context, tenantID, customerID, erasureKeyID, evidenceID, causationID, updatedBy string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.repo.GetByID(ctx, tenantID, customerID)
		if err != nil {
			return err
		}
		if c == nil {
			return errors.New("customer not found")
		}

		if c.LifecycleStatus != customer.StatusTerminated {
			event, err := c.Terminate("PII Erasure Request", causationID, evidenceID, updatedBy)
			if err != nil {
				return err
			}
			if err := u.publish(ctx, c.CustomerID, event); err != nil {
				return err
			}
		}

		c.PIIErasureKeyID = erasureKeyID
		now := time.Now().UTC()
		c.ErasedAt = &now
		c.ErasedBy = updatedBy
		c.CausationID = causationID
		c.EvidenceID = evidenceID

		if err := u.repo.Update(ctx, c); err != nil {
			return err
		}

		erasedEvent := &customer.CustomerEvent{
			CustomerID:          c.CustomerID,
			PartyID:             c.PartyID,
			TenantID:            c.TenantID,
			BrandID:             c.BrandID,
			EventType:           "customer.customer.erased.v1",
			LifecycleStatus:     c.LifecycleStatus,
			DataResidencyRegion: c.DataResidencyRegion,
			JurisdictionCode:    c.JurisdictionCode,
			CausationID:         causationID,
			Reason:              "Crypto-shredded PII",
			Timestamp:           now,
		}

		return u.publish(ctx, c.CustomerID, erasedEvent)
	})
}

func (u *customerUsecase) mutate(ctx context.Context, tenantID, customerID string, apply func(*customer.Customer) (*customer.CustomerEvent, error)) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.repo.GetByID(ctx, tenantID, customerID)
		if err != nil {
			return err
		}
		if c == nil {
			return errors.New("customer not found")
		}
		event, err := apply(c)
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, c); err != nil {
			return err
		}
		return u.publish(ctx, c.CustomerID, event)
	})
}

func (u *customerUsecase) publish(ctx context.Context, customerID string, event *customer.CustomerEvent) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return u.outboxRepo.Create(ctx, &outbox.Outbox{
		AggregateType: "Customer",
		AggregateID:   customerID,
		EventType:     event.EventType,
		PayloadJSON:   string(payload),
		Status:        "PENDING",
	})
}
