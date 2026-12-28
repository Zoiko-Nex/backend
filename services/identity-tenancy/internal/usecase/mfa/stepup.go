package mfa

import (
	"context"
	"errors"
	"time"

	"zoikonex/identity-tenancy/internal/domain/mfa"
)

// stepUpWindow is how far back wrong codes count against a person. A new
// challenge per try would otherwise give a stolen session endless guesses.
const stepUpWindow = 15 * time.Minute

// StepUp checks a signed-in person's current code before a sensitive action.
func (u *usecase) StepUp(ctx context.Context, identityID, tenantID, purpose, code string) error {
	var refused error
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		failures, err := u.repo.LockFailures(ctx, identityID, u.now().Add(-stepUpWindow))
		if err != nil {
			return err
		}
		if failures >= mfa.MaxChallengeAttempts {
			return mfa.ErrTooManyAttempts
		}
		token, err := u.CreateChallenge(ctx, identityID, tenantID)
		if err != nil {
			return err
		}
		_, err = u.VerifyChallenge(ctx, token, code)
		if errors.Is(err, mfa.ErrInvalidCode) {
			refused = err // saved, so that it counts
			return nil
		}
		if err != nil {
			return err
		}
		return u.emit(ctx, identityID, "StepUpConfirmed", map[string]any{
			"identity_id": identityID, "tenant_id": tenantID, "purpose": purpose, "timestamp": u.now()})
	})
	if err != nil {
		return err
	}
	return refused
}
