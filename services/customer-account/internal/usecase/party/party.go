package party

import (
	"context"
	"encoding/json"

	"zoikonex/customer-account/internal/domain/outbox"
	"zoikonex/customer-account/internal/domain/party"
	"zoikonex/customer-account/internal/repository/piivault"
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
	PIIToken            string // from a service that stored the name itself; else Name
	Name                *party.Name
	DataResidencyRegion string
	JurisdictionCode    string

	// Provenance / tracing (ZN-ADR-007 baseline, ZN-ADR-010 envelope).
	CausationID   string
	CorrelationID string
	TraceID       string
	SourceSystem  string
	CreatedBy     string
}

// PartyUsecase orchestrates Party aggregate operations. A name passes through to
// the vault; only its token is kept, published or returned (ZN-ADR-013).
type PartyUsecase interface {
	CreateParty(ctx context.Context, in CreatePartyInput) (*party.Party, error)
	GetParty(ctx context.Context, tenantID, partyID string) (*party.Party, error)
	// UpdatePIIToken replaces the vault reference (re-key or subject PII update).
	UpdatePIIToken(ctx context.Context, tenantID, partyID, newToken, causationID, updatedBy string) (*party.Party, error)
	// Rename puts the new name in the vault and points the party at it.
	Rename(ctx context.Context, tenantID, partyID string, name party.Name, causationID, updatedBy string) (*party.Party, error)
	SuspendParty(ctx context.Context, tenantID, partyID, reason, causationID, updatedBy string) (*party.Party, error)
	ReactivateParty(ctx context.Context, tenantID, partyID, causationID, updatedBy string) (*party.Party, error)
}

// Vault keeps the name. piivault.Client implements it.
type Vault interface {
	Store(ctx context.Context, tenantID, brandID, subjectID string, fields map[string]string) (string, error)
}

type Option func(*partyUsecase)

// WithVault lets a party be created and renamed by name. Without it both are refused.
func WithVault(v Vault) Option { return func(u *partyUsecase) { u.vault = v } }

type partyUsecase struct {
	vault      Vault
	repo       party.PartyRepository
	outboxRepo outbox.OutboxRepository
	txManager  postgres.TxManager
}

func NewPartyUsecase(repo party.PartyRepository, outboxRepo outbox.OutboxRepository, txManager postgres.TxManager, opts ...Option) PartyUsecase {
	u := &partyUsecase{repo: repo, outboxRepo: outboxRepo, txManager: txManager}
	for _, o := range opts {
		o(u)
	}
	return u
}

func (u *partyUsecase) CreateParty(ctx context.Context, in CreatePartyInput) (*party.Party, error) {
	var name map[string]string
	if in.Name != nil {
		var err error
		if name, err = in.Name.Fields(in.PartyType); err != nil {
			return nil, err
		}
		if u.vault == nil {
			return nil, piivault.ErrUnavailable
		}
	}
	var created *party.Party
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		if name != nil {
			var err error
			if in.PIIToken, err = u.vault.Store(ctx, in.TenantID, in.BrandID, in.ID, name); err != nil {
				return err
			}
		}
		p := &party.Party{}
		event, err := p.Create(
			in.ID, in.TenantID, in.BrandID, in.PartyType, in.PIIToken,
			in.DataResidencyRegion, in.JurisdictionCode,
			in.CausationID, in.CorrelationID, in.TraceID, in.SourceSystem, in.CreatedBy,
		)
		if err != nil {
			return err
		}
		if in.Name != nil {
			p.MaskedName = in.Name.Masked()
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
		return nil, party.ErrNotFound
	}
	return p, nil
}

func (u *partyUsecase) UpdatePIIToken(ctx context.Context, tenantID, partyID, newToken, causationID, updatedBy string) (*party.Party, error) {
	return u.mutate(ctx, tenantID, partyID, func(p *party.Party) (*party.PartyEvent, error) {
		return p.UpdatePIIToken(newToken, causationID, updatedBy)
	})
}

func (u *partyUsecase) Rename(ctx context.Context, tenantID, partyID string, name party.Name, causationID, updatedBy string) (*party.Party, error) {
	if u.vault == nil {
		return nil, piivault.ErrUnavailable
	}
	return u.mutate(ctx, tenantID, partyID, func(p *party.Party) (*party.PartyEvent, error) {
		fields, err := name.Fields(p.PartyType)
		if err != nil {
			return nil, err
		}
		token, err := u.vault.Store(ctx, p.TenantID, p.BrandID, p.PartyID, fields)
		if err != nil {
			return nil, err
		}
		p.MaskedName = name.Masked()
		return p.UpdatePIIToken(token, causationID, updatedBy)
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
			return party.ErrNotFound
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
