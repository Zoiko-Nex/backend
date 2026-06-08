package party

import (
	"context"
	"encoding/json"
	"errors"

	"zoikonex/customer-account/internal/domain/outbox"
	"zoikonex/customer-account/internal/domain/party"
	"zoikonex/customer-account/internal/repository/postgres"
	"time"
)

type PartyUsecase interface {
	CreateParty(ctx context.Context, id, tenantID, brandID, partyType, firstName, middleName, lastName, legalName string, dob *time.Time, traceID, correlationID string) (*party.Party, error)
	GetParty(ctx context.Context, tenantID, partyID string) (*party.Party, error)
	UpdateParty(ctx context.Context, tenantID, partyID, firstName, middleName, lastName, legalName string) (*party.Party, error)
}

type partyUsecase struct {
	repo      party.PartyRepository
	outboxRepo outbox.OutboxRepository
	txManager postgres.TxManager
}

func NewPartyUsecase(repo party.PartyRepository, outboxRepo outbox.OutboxRepository, txManager postgres.TxManager) PartyUsecase {
	return &partyUsecase{repo: repo, outboxRepo: outboxRepo, txManager: txManager}
}

func (u *partyUsecase) CreateParty(ctx context.Context, id, tenantID, brandID, partyType, firstName, middleName, lastName, legalName string, dob *time.Time, traceID, correlationID string) (*party.Party, error) {
	var created *party.Party
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		p := &party.Party{}
		event, err := p.Create(id, tenantID, brandID, partyType, firstName, middleName, lastName, legalName, dob, traceID, correlationID)
		if err != nil {
			return err
		}

		if err := u.repo.Create(ctx, p); err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		if err := u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Party",
			AggregateID:   p.PartyID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}); err != nil {
			return err
		}

		created = p
		return nil
	})
	return created, err
}

func (u *partyUsecase) GetParty(ctx context.Context, tenantID, partyID string) (*party.Party, error) {
	p, err := u.repo.GetByID(ctx, tenantID, partyID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, errors.New("party not found")
	}
	return p, nil
}

func (u *partyUsecase) UpdateParty(ctx context.Context, tenantID, partyID, firstName, middleName, lastName, legalName string) (*party.Party, error) {
	var updated *party.Party
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := u.repo.GetByID(ctx, tenantID, partyID)
		if err != nil {
			return err
		}
		if p == nil {
			return errors.New("party not found")
		}

		event, err := p.Update(firstName, middleName, lastName, legalName)
		if err != nil {
			return err
		}

		if err := u.repo.Update(ctx, p); err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		if err := u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Party",
			AggregateID:   p.PartyID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}); err != nil {
			return err
		}

		updated = p
		return nil
	})
	return updated, err
}
