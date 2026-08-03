package identity

import (
	"context"
	"errors"

	"zoikonex/identity-tenancy/internal/domain/audit"
	"zoikonex/identity-tenancy/internal/domain/session"
	"zoikonex/identity-tenancy/internal/domain/user"
)

// fakeUserRepo is an in-memory stand-in for user.UserRepository.
type fakeUserRepo struct {
	users       map[string]*user.User
	createErr   error
	getErr      error
	updateErr   error
	updateCalls int
}

func newFakeUserRepo() *fakeUserRepo {
	return &fakeUserRepo{users: map[string]*user.User{}}
}

func (f *fakeUserRepo) Create(ctx context.Context, u *user.User) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *u
	f.users[u.ID] = &cp
	return nil
}

func (f *fakeUserRepo) GetByID(ctx context.Context, id string) (*user.User, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	u, ok := f.users[id]
	if !ok {
		return nil, nil
	}
	cp := *u
	return &cp, nil
}

func (f *fakeUserRepo) GetByEmail(ctx context.Context, tenantID, email string) (*user.User, error) {
	for _, u := range f.users {
		if u.TenantID == tenantID && u.Email == email {
			cp := *u
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeUserRepo) Update(ctx context.Context, u *user.User) error {
	f.updateCalls++
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.users[u.ID]; !ok {
		return errors.New("not found")
	}
	cp := *u
	f.users[u.ID] = &cp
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

// fakeCredentialRepo is an in-memory stand-in for user.CredentialRepository.
type fakeCredentialRepo struct {
	auths             map[string]*user.Authenticator // keyed by identity ID
	passwordHistory   []user.PasswordHistory
	webAuthn          []user.WebAuthnCredential
	createErr         error
	getByIDErr        error
	getByIdentityErr  error
	updateErr         error
	addHistoryErr     error
	addWebAuthnErr    error
	updateCalls       int
}

func newFakeCredentialRepo() *fakeCredentialRepo {
	return &fakeCredentialRepo{auths: map[string]*user.Authenticator{}}
}

func (f *fakeCredentialRepo) Create(ctx context.Context, auth *user.Authenticator) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *auth
	f.auths[auth.IdentityID] = &cp
	return nil
}

func (f *fakeCredentialRepo) GetByID(ctx context.Context, id string) (*user.Authenticator, error) {
	if f.getByIDErr != nil {
		return nil, f.getByIDErr
	}
	for _, a := range f.auths {
		if a.ID == id {
			cp := *a
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeCredentialRepo) GetByIdentityID(ctx context.Context, identityID string) (*user.Authenticator, error) {
	if f.getByIdentityErr != nil {
		return nil, f.getByIdentityErr
	}
	a, ok := f.auths[identityID]
	if !ok {
		return nil, nil
	}
	cp := *a
	return &cp, nil
}

func (f *fakeCredentialRepo) Update(ctx context.Context, auth *user.Authenticator) error {
	f.updateCalls++
	if f.updateErr != nil {
		return f.updateErr
	}
	cp := *auth
	f.auths[auth.IdentityID] = &cp
	return nil
}

func (f *fakeCredentialRepo) AddPasswordHistory(ctx context.Context, history *user.PasswordHistory) error {
	if f.addHistoryErr != nil {
		return f.addHistoryErr
	}
	f.passwordHistory = append(f.passwordHistory, *history)
	return nil
}

func (f *fakeCredentialRepo) GetPasswordHistory(ctx context.Context, authenticatorID string, limit int) ([]user.PasswordHistory, error) {
	return f.passwordHistory, nil
}

func (f *fakeCredentialRepo) AddWebAuthn(ctx context.Context, cred *user.WebAuthnCredential) error {
	if f.addWebAuthnErr != nil {
		return f.addWebAuthnErr
	}
	f.webAuthn = append(f.webAuthn, *cred)
	return nil
}

func (f *fakeCredentialRepo) GetWebAuthnByKeyID(ctx context.Context, authenticatorID, keyID string) (*user.WebAuthnCredential, error) {
	for _, c := range f.webAuthn {
		if c.AuthenticatorID == authenticatorID && c.KeyID == keyID {
			cp := c
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeCredentialRepo) UpdateWebAuthnCounter(ctx context.Context, id string, counter int) error {
	return nil
}

// fakeServiceAccountRepo is an in-memory stand-in for user.ServiceAccountRepository.
type fakeServiceAccountRepo struct {
	accounts      map[string]*user.ServiceAccount
	keysByHash    map[string]*user.APIKey
	clientsByID   map[string]*user.ClientCredential
	createErr     error
	getErr        error
	updateErr     error
	issueKeyErr   error
	getKeyErr     error
	updateKeyErr  error
	registerErr   error
	getClientErr  error
	updateClErr   error
}

func newFakeServiceAccountRepo() *fakeServiceAccountRepo {
	return &fakeServiceAccountRepo{
		accounts:    map[string]*user.ServiceAccount{},
		keysByHash:  map[string]*user.APIKey{},
		clientsByID: map[string]*user.ClientCredential{},
	}
}

func (f *fakeServiceAccountRepo) Create(ctx context.Context, sa *user.ServiceAccount) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *sa
	f.accounts[sa.ID] = &cp
	return nil
}

func (f *fakeServiceAccountRepo) GetByID(ctx context.Context, id string) (*user.ServiceAccount, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	sa, ok := f.accounts[id]
	if !ok {
		return nil, nil
	}
	cp := *sa
	return &cp, nil
}

func (f *fakeServiceAccountRepo) GetByName(ctx context.Context, tenantID, name string) (*user.ServiceAccount, error) {
	for _, sa := range f.accounts {
		if sa.TenantID == tenantID && sa.TechnicalName == name {
			cp := *sa
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeServiceAccountRepo) Update(ctx context.Context, sa *user.ServiceAccount) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.accounts[sa.ID]; !ok {
		return errors.New("not found")
	}
	cp := *sa
	f.accounts[sa.ID] = &cp
	return nil
}

func (f *fakeServiceAccountRepo) IssueKey(ctx context.Context, key *user.APIKey) error {
	if f.issueKeyErr != nil {
		return f.issueKeyErr
	}
	cp := *key
	f.keysByHash[key.TokenHash] = &cp
	return nil
}

func (f *fakeServiceAccountRepo) GetKeyByHash(ctx context.Context, hash string) (*user.APIKey, error) {
	if f.getKeyErr != nil {
		return nil, f.getKeyErr
	}
	key, ok := f.keysByHash[hash]
	if !ok {
		return nil, nil
	}
	cp := *key
	return &cp, nil
}

func (f *fakeServiceAccountRepo) GetKeyByPrefix(ctx context.Context, prefix string) (*user.APIKey, error) {
	for _, k := range f.keysByHash {
		if k.TokenPrefix == prefix {
			cp := *k
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeServiceAccountRepo) UpdateKey(ctx context.Context, key *user.APIKey) error {
	if f.updateKeyErr != nil {
		return f.updateKeyErr
	}
	cp := *key
	f.keysByHash[key.TokenHash] = &cp
	return nil
}

func (f *fakeServiceAccountRepo) RegisterClient(ctx context.Context, client *user.ClientCredential) error {
	if f.registerErr != nil {
		return f.registerErr
	}
	cp := *client
	f.clientsByID[client.ClientID] = &cp
	return nil
}

func (f *fakeServiceAccountRepo) GetClientByID(ctx context.Context, clientID string) (*user.ClientCredential, error) {
	if f.getClientErr != nil {
		return nil, f.getClientErr
	}
	client, ok := f.clientsByID[clientID]
	if !ok {
		return nil, nil
	}
	cp := *client
	return &cp, nil
}

func (f *fakeServiceAccountRepo) UpdateClient(ctx context.Context, client *user.ClientCredential) error {
	if f.updateClErr != nil {
		return f.updateClErr
	}
	if _, ok := f.clientsByID[client.ClientID]; !ok {
		return errors.New("not found")
	}
	cp := *client
	f.clientsByID[client.ClientID] = &cp
	return nil
}

// fakeSessionRepo is an in-memory stand-in for session.SessionRepository.
type fakeSessionRepo struct {
	sessions      map[string]*session.Session
	createErr     error
	getErr        error
	deleteErr     error
	deleteByUsrErr error
}

func newFakeSessionRepo() *fakeSessionRepo {
	return &fakeSessionRepo{sessions: map[string]*session.Session{}}
}

func (f *fakeSessionRepo) Create(ctx context.Context, s *session.Session) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *s
	f.sessions[s.ID] = &cp
	return nil
}

func (f *fakeSessionRepo) GetByID(ctx context.Context, id string) (*session.Session, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	s, ok := f.sessions[id]
	if !ok {
		return nil, nil
	}
	cp := *s
	return &cp, nil
}

func (f *fakeSessionRepo) GetByRefreshToken(ctx context.Context, hash string) (*session.Session, error) {
	for _, s := range f.sessions {
		if s.RefreshTokenHash == hash {
			cp := *s
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeSessionRepo) ConsumeByRefreshToken(ctx context.Context, hash string) (*session.Session, error) {
	for _, s := range f.sessions {
		if s.RefreshTokenHash == hash {
			cp := *s
			delete(f.sessions, s.ID)
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeSessionRepo) Delete(ctx context.Context, id string) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	delete(f.sessions, id)
	return nil
}

func (f *fakeSessionRepo) ListByUserID(ctx context.Context, userID string) ([]*session.Session, error) {
	var out []*session.Session
	for _, s := range f.sessions {
		if s.UserID == userID {
			cp := *s
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (f *fakeSessionRepo) DeleteByUserID(ctx context.Context, userID string) error {
	if f.deleteByUsrErr != nil {
		return f.deleteByUsrErr
	}
	for id, s := range f.sessions {
		if s.UserID == userID {
			delete(f.sessions, id)
		}
	}
	return nil
}
