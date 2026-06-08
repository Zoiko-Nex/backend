package customer

import (
	"context"
	"encoding/json"
	"errors"

	"zoikonex/customer-account/internal/domain/customer"
	"zoikonex/customer-account/internal/domain/outbox"
	"zoikonex/customer-account/internal/repository/postgres"
)

type CustomerUsecase interface {
	CreateCustomer(ctx context.Context, id, partyID, tenantID, brandID, customerType, segment, traceID, correlationID string) (*customer.Customer, error)
	GetCustomer(ctx context.Context, tenantID, customerID string) (*customer.Customer, error)
	SubmitForKYC(ctx context.Context, tenantID, customerID string) error
	ActivateCustomer(ctx context.Context, tenantID, customerID string) error
	SuspendCustomer(ctx context.Context, tenantID, customerID, reason string) error
	TerminateCustomer(ctx context.Context, tenantID, customerID, reason string) error
}

type customerUsecase struct {
	repo       customer.CustomerRepository
	outboxRepo outbox.OutboxRepository
	txManager  postgres.TxManager
}

func NewCustomerUsecase(repo customer.CustomerRepository, outboxRepo outbox.OutboxRepository, txManager postgres.TxManager) CustomerUsecase {
	return &customerUsecase{repo: repo, outboxRepo: outboxRepo, txManager: txManager}
}

func (u *customerUsecase) CreateCustomer(ctx context.Context, id, partyID, tenantID, brandID, customerType, segment, traceID, correlationID string) (*customer.Customer, error) {
	var created *customer.Customer
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c := &customer.Customer{}
		event, err := c.Create(id, partyID, tenantID, brandID, customerType, segment, traceID, correlationID)
		if err != nil {
			return err
		}

		if err := u.repo.Create(ctx, c); err != nil {
			return err
		}

		payload, _ := json.Marshal(event)
		if err := u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Customer",
			AggregateID:   c.CustomerID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}); err != nil {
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

func (u *customerUsecase) SubmitForKYC(ctx context.Context, tenantID, customerID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.repo.GetByID(ctx, tenantID, customerID)
		if err != nil {
			return err
		}
		if c == nil {
			return errors.New("customer not found")
		}
		event, err := c.SubmitForKYC()
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, c); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{AggregateType: "Customer", AggregateID: c.CustomerID, EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING"})
	})
}

func (u *customerUsecase) ActivateCustomer(ctx context.Context, tenantID, customerID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.repo.GetByID(ctx, tenantID, customerID)
		if err != nil {
			return err
		}
		if c == nil {
			return errors.New("customer not found")
		}
		event, err := c.Activate()
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, c); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{AggregateType: "Customer", AggregateID: c.CustomerID, EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING"})
	})
}

func (u *customerUsecase) SuspendCustomer(ctx context.Context, tenantID, customerID, reason string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.repo.GetByID(ctx, tenantID, customerID)
		if err != nil {
			return err
		}
		if c == nil {
			return errors.New("customer not found")
		}
		event, err := c.Suspend(reason)
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, c); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{AggregateType: "Customer", AggregateID: c.CustomerID, EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING"})
	})
}

func (u *customerUsecase) TerminateCustomer(ctx context.Context, tenantID, customerID, reason string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.repo.GetByID(ctx, tenantID, customerID)
		if err != nil {
			return err
		}
		if c == nil {
			return errors.New("customer not found")
		}
		event, err := c.Terminate(reason)
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, c); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{AggregateType: "Customer", AggregateID: c.CustomerID, EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING"})
	})
}
