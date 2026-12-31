package identity

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"golang.org/x/crypto/bcrypt"

	"zoikonex/identity-tenancy/internal/domain/audit"
	"zoikonex/identity-tenancy/internal/domain/user"
	"zoikonex/identity-tenancy/internal/repository/postgres"
)

type CredentialUsecase interface {
	BindCredential(ctx context.Context, id, identityID, passwordHash, mfaSecret string) error
	VerifyPassword(ctx context.Context, identityID, password string, verifyFn func(storedHash, rawPassword string) bool) (bool, error)
	UpdatePassword(ctx context.Context, identityID, newHash string) error
	// CheckReuse refuses the current password and the last five.
	CheckReuse(ctx context.Context, identityID, password string) error
	// EndSessions refuses every session the person has signed in to so far.
	EndSessions(ctx context.Context, identityID string) error
	// SessionValid is false for a session signed in before the last password
	// change or EndSessions.
	SessionValid(ctx context.Context, identityID string, signedInAt time.Time) (bool, error)
	AddWebAuthn(ctx context.Context, id, identityID, keyID, publicKey string) error
}

type credentialUsecase struct {
	repo       user.CredentialRepository
	outboxRepo audit.OutboxRepository
	txManager  postgres.TxManager
}

func NewCredentialUsecase(repo user.CredentialRepository, outboxRepo audit.OutboxRepository, txManager postgres.TxManager) CredentialUsecase {
	return &credentialUsecase{
		repo:       repo,
		outboxRepo: outboxRepo,
		txManager:  txManager,
	}
}

func (u *credentialUsecase) BindCredential(ctx context.Context, id, identityID, passwordHash, mfaSecret string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		auth := &user.Authenticator{}
		event, err := auth.Bind(id, identityID, passwordHash, mfaSecret)
		if err != nil {
			return err
		}

		err = u.repo.Create(ctx, auth)
		if err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "Credential",
			AggregateID:   auth.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *credentialUsecase) VerifyPassword(
	ctx context.Context,
	identityID, password string,
	verifyFn func(storedHash, rawPassword string) bool,
) (bool, error) {
	var verified bool
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		auth, err := u.repo.GetByIdentityID(ctx, identityID)
		if err != nil {
			return err
		}
		if auth == nil {
			return errors.New("authenticator not found")
		}

		if auth.LockedUntil != nil && time.Now().UTC().Before(*auth.LockedUntil) {
			return user.ErrAccountLocked
		}

		match := verifyFn(auth.PasswordHash, password)
		if !match {
			event, err := auth.RecordFailure()
			if err != nil {
				return err
			}

			err = u.repo.Update(ctx, auth)
			if err != nil {
				return err
			}

			if event != nil {
				payload, err := json.Marshal(event)
				if err != nil {
					return err
				}

				outboxMsg := &audit.Outbox{
					AggregateType: "Credential",
					AggregateID:   auth.ID,
					EventType:     event.EventType,
					PayloadJSON:   string(payload),
					Status:        "PENDING",
				}
				err = u.outboxRepo.Create(ctx, outboxMsg)
				if err != nil {
					return err
				}
			}

			verified = false
			return nil
		}

		// On successful match, reset failure count
		auth.ResetFailure()
		err = u.repo.Update(ctx, auth)
		if err != nil {
			return err
		}

		verified = true
		return nil
	})

	if err != nil {
		return false, err
	}

	return verified, nil
}

func (u *credentialUsecase) UpdatePassword(ctx context.Context, identityID, newHash string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		auth, err := u.repo.GetByIdentityID(ctx, identityID)
		if err != nil {
			return err
		}
		if auth == nil {
			return errors.New("authenticator not found")
		}

		// Domain validation check for password history matching (past 5 history checks)
		previous := auth.PasswordHash
		err = auth.UpdatePassword(newHash)
		if err != nil {
			return err
		}

		err = u.repo.Update(ctx, auth)
		if err != nil {
			return err
		}

		// Insert previous hash to histories
		hist := &user.PasswordHistory{
			AuthenticatorID: auth.ID,
			PasswordHash:    previous,
			SetAt:           time.Now().UTC(),
		}
		err = u.repo.AddPasswordHistory(ctx, hist)
		if err != nil {
			return err
		}

		event := &user.IdentityEvent{
			IdentityID:   auth.IdentityID,
			CredentialID: auth.ID,
			EventType:    "CredentialPasswordUpdated",
			Timestamp:    time.Now().UTC(),
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "Credential",
			AggregateID:   auth.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *credentialUsecase) CheckReuse(ctx context.Context, identityID, password string) error {
	auth, err := u.repo.GetByIdentityID(ctx, identityID)
	if err != nil {
		return err
	}
	if auth == nil {
		return errors.New("authenticator not found")
	}
	hashes := []string{auth.PasswordHash}
	for _, h := range auth.PasswordHistory {
		hashes = append(hashes, h.PasswordHash)
	}
	for _, h := range hashes {
		if bcrypt.CompareHashAndPassword([]byte(h), []byte(password)) == nil {
			return user.ErrPasswordHistoryMatch
		}
	}
	return nil
}

func (u *credentialUsecase) EndSessions(ctx context.Context, identityID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		auth, err := u.repo.GetByIdentityID(ctx, identityID)
		if err != nil {
			return err
		}
		if auth == nil {
			return nil // no credential, so no sessions
		}
		auth.EndSessions()
		return u.repo.Update(ctx, auth)
	})
}

func (u *credentialUsecase) SessionValid(ctx context.Context, identityID string, signedInAt time.Time) (bool, error) {
	auth, err := u.repo.GetByIdentityID(ctx, identityID)
	if err != nil {
		return false, err
	}
	return auth.SessionValid(signedInAt), nil
}

func (u *credentialUsecase) AddWebAuthn(ctx context.Context, id, identityID, keyID, publicKey string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		auth, err := u.repo.GetByIdentityID(ctx, identityID)
		if err != nil {
			return err
		}
		if auth == nil {
			return errors.New("authenticator not found")
		}

		webAuthn := &user.WebAuthnCredential{
			ID:              id,
			AuthenticatorID: auth.ID,
			KeyID:           keyID,
			PublicKey:       publicKey,
			Counter:         0,
			CreatedAt:       time.Now().UTC(),
		}

		err = u.repo.AddWebAuthn(ctx, webAuthn)
		if err != nil {
			return err
		}

		event := &user.IdentityEvent{
			IdentityID:   auth.IdentityID,
			CredentialID: auth.ID,
			EventType:    "WebAuthnCredentialAdded",
			Timestamp:    time.Now().UTC(),
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "Credential",
			AggregateID:   auth.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}
