package invite

import (
	"context"
	"errors"

	"zoikonex/identity-tenancy/internal/domain/audit"
	"zoikonex/identity-tenancy/internal/domain/invite"
)

// fakeInviteRepo is an in-memory stand-in for invite.InviteRepository.
type fakeInviteRepo struct {
	byTokenHash map[string]*invite.Invite
	createErr   error
	getErr      error
	updateErr   error
	pendingErr  error
}

func newFakeInviteRepo() *fakeInviteRepo {
	return &fakeInviteRepo{byTokenHash: map[string]*invite.Invite{}}
}

func (f *fakeInviteRepo) Create(ctx context.Context, inv *invite.Invite) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *inv
	f.byTokenHash[inv.TokenHash] = &cp
	return nil
}

func (f *fakeInviteRepo) GetByTokenHash(ctx context.Context, tokenHash string) (*invite.Invite, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	inv, ok := f.byTokenHash[tokenHash]
	if !ok {
		return nil, nil
	}
	cp := *inv
	return &cp, nil
}

func (f *fakeInviteRepo) GetPendingByEmail(ctx context.Context, tenantID, email string) (*invite.Invite, error) {
	if f.pendingErr != nil {
		return nil, f.pendingErr
	}
	for _, inv := range f.byTokenHash {
		if inv.TenantID == tenantID && inv.Email == email && inv.Status == invite.StatusPending {
			cp := *inv
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeInviteRepo) Update(ctx context.Context, inv *invite.Invite) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.byTokenHash[inv.TokenHash]; !ok {
		return errors.New("not found")
	}
	cp := *inv
	f.byTokenHash[inv.TokenHash] = &cp
	return nil
}

// fakeOutboxRepo is an in-memory stand-in for audit.OutboxRepository.
type fakeOutboxRepo struct {
	messages  []*audit.Outbox
	createErr error
}

func (f *fakeOutboxRepo) Create(ctx context.Context, msg *audit.Outbox) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.messages = append(f.messages, msg)
	return nil
}

func (f *fakeOutboxRepo) GetPending(ctx context.Context, limit int) ([]audit.Outbox, error) {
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
