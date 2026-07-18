package party

import (
	"context"
	"errors"

	"zoikonex/customer-account/internal/domain/outbox"
	"zoikonex/customer-account/internal/domain/party"
)

// fakePartyRepo is an in-memory stand-in for party.PartyRepository.
type fakePartyRepo struct {
	parties     map[string]*party.Party
	createErr   error
	getErr      error
	updateErr   error
	updateCalls int
}

func newFakePartyRepo() *fakePartyRepo {
	return &fakePartyRepo{parties: map[string]*party.Party{}}
}

func (f *fakePartyRepo) Create(ctx context.Context, p *party.Party) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *p
	f.parties[p.PartyID] = &cp
	return nil
}

func (f *fakePartyRepo) GetByID(ctx context.Context, tenantID, partyID string) (*party.Party, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	p, ok := f.parties[partyID]
	if !ok || p.TenantID != tenantID {
		return nil, nil
	}
	cp := *p
	return &cp, nil
}

func (f *fakePartyRepo) Update(ctx context.Context, p *party.Party) error {
	f.updateCalls++
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.parties[p.PartyID]; !ok {
		return errors.New("not found")
	}
	cp := *p
	f.parties[p.PartyID] = &cp
	return nil
}

// fakeOutboxRepo is an in-memory stand-in for outbox.OutboxRepository.
type fakeOutboxRepo struct {
	messages  []*outbox.Outbox
	createErr error
}

func (f *fakeOutboxRepo) Create(ctx context.Context, msg *outbox.Outbox) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.messages = append(f.messages, msg)
	return nil
}

func (f *fakeOutboxRepo) GetPending(ctx context.Context, limit int) ([]outbox.Outbox, error) {
	return nil, nil
}

func (f *fakeOutboxRepo) MarkProcessed(ctx context.Context, id string) error {
	return nil
}

// fakeTxManager runs the given function inline, with no real transaction semantics.
type fakeTxManager struct{}

func (f *fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}
