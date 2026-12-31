package mfa

import (
	"context"
	"errors"

	"zoikonex/identity-tenancy/internal/domain/mfa"
)

// Setting up a second factor at sign-in. The password was right, but the tenant
// requires a second factor and the person has none, so they get a setup token
// instead of a session. The token names the person; the caller never does.
//
// None of this works for someone who has a second factor: BeginEnrolment and
// ConfirmEnrolment refuse, so a password alone cannot replace an authenticator.

// CreateSetupChallenge issues the setup token, after the password was checked.
func (u *usecase) CreateSetupChallenge(ctx context.Context, identityID, tenantID string) (string, error) {
	return u.createChallenge(ctx, identityID, tenantID, mfa.SetupTTL)
}

// SetupIdentity says whose setup token this is, while it can still be used.
func (u *usecase) SetupIdentity(ctx context.Context, token string) (string, error) {
	c, err := u.openChallenge(ctx, token)
	if err != nil {
		return "", err
	}
	return c.IdentityID, nil
}

// BeginSetup makes the secret for the authenticator app. Asking again makes a
// new one, and the earlier one stops working.
func (u *usecase) BeginSetup(ctx context.Context, token, issuer, account string) (*Enrolment, error) {
	c, err := u.openChallenge(ctx, token)
	if err != nil {
		return nil, err
	}
	return u.BeginEnrolment(ctx, c.IdentityID, issuer, account)
}

// ConfirmSetup turns the second factor on with a code from the app, uses the
// token up, and returns the recovery codes.
func (u *usecase) ConfirmSetup(ctx context.Context, token, code string) ([]string, error) {
	c, err := u.openChallenge(ctx, token)
	if err != nil {
		return nil, err
	}
	var codes []string
	err = u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		// First, so that of two requests at once only one goes on.
		consumed, err := u.repo.ConsumeChallenge(ctx, c.ID, u.now())
		if err != nil {
			return err
		}
		if !consumed {
			return mfa.ErrChallengeNotFound
		}
		codes, err = u.ConfirmEnrolment(ctx, c.IdentityID, code)
		return err
	})
	if errors.Is(err, mfa.ErrInvalidCode) {
		return nil, u.countWrongCode(ctx, c.ID)
	}
	if err != nil {
		return nil, err
	}
	return codes, nil
}
