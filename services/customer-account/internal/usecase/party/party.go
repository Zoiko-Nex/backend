package party

import (
	"context"
	"encoding/json"
	"errors"

	"zoikonex/customer-account/internal/domain/outbox"
	"zoikonex/customer-account/internal/domain/party"
	"zoikonex/customer-account/internal/repository/postgres"
)

// CreatePartyInput carries everything needed to create a Party.
//
// ZN-ADR-013: PIIToken is REQUIRED and is obtained by the caller from the
// identity-tenancy PII vault BEFORE invoking this usecase. No raw PII
// (name, DOB, legal name) crosses this boundary — this service never sees it.
type CreatePartyInput struct {
	ID                  string
	TenantID            string
	BrandID             string
	PartyType           string
	PIIToken            string
	DataResidencyRegion string
	JurisdictionCode    string

	// Provenance / tracing (ZN-ADR-007 baseline, ZN-ADR-010 envelope).
	CausationID   string
	CorrelationID string
	TraceID       string
	SourceSystem  string
	CreatedBy     string
}

// PartyUsecase orchestrates Party aggregate operations. The contract is
// PII-token based: callers supply opaque vault tokens, never raw PII.
type PartyUsecase interface {
	CreateParty(ctx context.Context, in CreatePartyInput) (*party.Party, error)
	GetParty(ctx context.Context, tenantID, partyID string) (*party.Party, error)
	// UpdatePIIToken replaces the vault reference (re-key or subject PII update).
	UpdatePIIToken(ctx context.Context, tenantID, partyID, newToken, causationID, updatedBy string) (*party.Party, error)
	SuspendParty(ctx context.Context, tenantID, partyID, reason, causationID, updatedBy string) (*party.Party, error)
	ReactivateParty(ctx context.Context, tenantID, partyID, causationID, updatedBy string) (*party.Party, error)
}

type partyUsecase struct {
	repo       party.PartyRepository
	outboxRepo outbox.OutboxRepository
	txManager  postgres.TxManager
}

func NewPartyUsecase(repo party.PartyRepository, outboxRepo outbox.OutboxRepository, txManager postgres.TxManager) PartyUsecase {
	return &partyUsecase{repo: repo, outboxRepo: outboxRepo, txManager: txManager}
}

func (u *partyUsecase) CreateParty(ctx context.Context, in CreatePartyInput) (*party.Party, error) {
	var created *party.Party
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		p := &party.Party{}
		event, err := p.Create(
			in.ID, in.TenantID, in.BrandID, in.PartyType, in.PIIToken,
			in.DataResidencyRegion, in.JurisdictionCode,
			in.CausationID, in.CorrelationID, in.TraceID, in.SourceSystem, in.CreatedBy,
		)
		if err != nil {
			return err
		}
		if err := u.repo.Create(ctx, p); err != nil {
			return err
		}
		if err := u.publish(ctx, p.PartyID, event); err != nil {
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

func (u *partyUsecase) UpdatePIIToken(ctx context.Context, tenantID, partyID, newToken, causationID, updatedBy string) (*party.Party, error) {
	return u.mutate(ctx, tenantID, partyID, func(p *party.Party) (*party.PartyEvent, error) {
		return p.UpdatePIIToken(newToken, causationID, updatedBy)
	})
}

func (u *partyUsecase) SuspendParty(ctx context.Context, tenantID, partyID, reason, causationID, updatedBy string) (*party.Party, error) {
	return u.mutate(ctx, tenantID, partyID, func(p *party.Party) (*party.PartyEvent, error) {
		return p.Suspend(causationID, reason, updatedBy)
	})
}

func (u *partyUsecase) ReactivateParty(ctx context.Context, tenantID, partyID, causationID, updatedBy string) (*party.Party, error) {
	return u.mutate(ctx, tenantID, partyID, func(p *party.Party) (*party.PartyEvent, error) {
		return p.Reactivate(causationID, updatedBy)
	})
}

// mutate loads the party, applies a domain transition, persists it with the
// optimistic-lock repo, and writes the resulting event to the outbox — all in
// one transaction (ZN-ADR-010).
func (u *partyUsecase) mutate(ctx context.Context, tenantID, partyID string, apply func(*party.Party) (*party.PartyEvent, error)) (*party.Party, error) {
	var updated *party.Party
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := u.repo.GetByID(ctx, tenantID, partyID)
		if err != nil {
			return err
		}
		if p == nil {
			return errors.New("party not found")
		}
		event, err := apply(p)
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, p); err != nil {
			return err
		}
		if err := u.publish(ctx, p.PartyID, event); err != nil {
			return err
		}
		updated = p
		return nil
	})
	return updated, err
}

func (u *partyUsecase) publish(ctx context.Context, partyID string, event *party.PartyEvent) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return u.outboxRepo.Create(ctx, &outbox.Outbox{
		AggregateType: "Party",
		AggregateID:   partyID,
		EventType:     event.EventType,
		PayloadJSON:   string(payload),
		Status:        "PENDING",
	})
}
