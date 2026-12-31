// Package staff turns a staff member's account off and on again, and turns off
// a second factor they have lost.
package staff

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"zoikonex/identity-tenancy/internal/domain/audit"
	"zoikonex/identity-tenancy/internal/domain/user"
	"zoikonex/identity-tenancy/internal/repository/postgres"
)

// maxReason keeps a reason to a few sentences.
const maxReason = 500

var (
	ErrNotFound       = errors.New("No such user in this tenant.")
	ErrSelf           = errors.New("You cannot do this to your own account. Ask another administrator.")
	ErrAdministrator  = errors.New("Only an administrator can do this to an administrator.")
	ErrReason         = errors.New("Give a reason of at most 500 characters.")
	ErrFactorRequired = errors.New("This tenant requires a second factor, and a person without one cannot sign in to set up a new one. Turn the requirement off first, and on again when they have set up their new authenticator.")
)

type Users interface {
	GetByID(ctx context.Context, id string) (*user.User, error)
}

type Accounts interface {
	SuspendUser(ctx context.Context, id, reason string) error
	UnlockUser(ctx context.Context, id string) error
}

type Credentials interface {
	EndSessions(ctx context.Context, identityID string) error
}

type SecondFactor interface {
	Disable(ctx context.Context, identityID string) error
	CancelChallenges(ctx context.Context, identityID string) error
	RequireMFA(ctx context.Context, tenantID string) (bool, error)
}

type Sessions interface {
	RevokeAllUserSessions(ctx context.Context, userID string) error
}

type Access interface {
	HasWildcardAccess(ctx context.Context, tenantID, subjectType, subjectID string) (bool, error)
}

type AuditLog interface {
	CreateAuditTrail(ctx context.Context, id, tenantID, eventType, actorID, actorType, ip, ua, payload string) (*audit.AuditTrail, error)
}

type Deps struct {
	Users    Users
	Accounts Accounts
	Creds    Credentials
	MFA      SecondFactor
	Sessions Sessions
	Access   Access
	Audit    AuditLog
	Tx       postgres.TxManager
	Logger   *slog.Logger
}

type Usecase struct{ Deps }

func New(d Deps) *Usecase { return &Usecase{d} }

// Actor is the signed-in person asking. Admin: full access to the tenant.
type Actor struct {
	ID    string
	Admin bool
}

// Suspend stops a person signing in and ends their sessions.
func (u *Usecase) Suspend(ctx context.Context, by Actor, tenantID, id, reason string) (*user.User, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" || utf8.RuneCountInString(reason) > maxReason {
		return nil, ErrReason
	}
	return u.change(ctx, by, tenantID, id, "STAFF_SUSPENDED", reason, func(ctx context.Context) error {
		if err := u.Accounts.SuspendUser(ctx, id, reason); err != nil {
			return err
		}
		return u.signOut(ctx, id)
	})
}

// Restore lets a suspended person sign in again. Their old sessions stay ended.
func (u *Usecase) Restore(ctx context.Context, by Actor, tenantID, id string) (*user.User, error) {
	return u.change(ctx, by, tenantID, id, "STAFF_RESTORED", "", func(ctx context.Context) error {
		return u.Accounts.UnlockUser(ctx, id)
	})
}

// TurnOffSecondFactor removes an authenticator the person has lost, with its
// recovery codes, and ends their sessions. The caller has checked the
// administrator's own second factor.
func (u *Usecase) TurnOffSecondFactor(ctx context.Context, by Actor, tenantID, id string) (*user.User, error) {
	required, err := u.MFA.RequireMFA(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if required {
		return nil, ErrFactorRequired
	}
	return u.change(ctx, by, tenantID, id, "STAFF_SECOND_FACTOR_TURNED_OFF", "", func(ctx context.Context) error {
		if err := u.signOut(ctx, id); err != nil {
			return err
		}
		return u.MFA.Disable(ctx, id)
	})
}

// signOut ends every session and every half-finished sign-in.
func (u *Usecase) signOut(ctx context.Context, id string) error {
	if err := u.Creds.EndSessions(ctx, id); err != nil {
		return err
	}
	return u.MFA.CancelChallenges(ctx, id)
}

// change checks who may do this to whom, then does it and writes the audit
// entry in one transaction.
func (u *Usecase) change(ctx context.Context, by Actor, tenantID, id, entry, reason string, do func(context.Context) error) (*user.User, error) {
	who, err := u.Users.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if who == nil || !strings.EqualFold(who.TenantID, tenantID) {
		return nil, ErrNotFound
	}
	if by.ID == "" || strings.EqualFold(by.ID, who.ID) {
		return nil, ErrSelf
	}
	if !by.Admin {
		admin, err := u.Access.HasWildcardAccess(ctx, who.TenantID, "User", who.ID)
		if err != nil {
			return nil, err
		}
		if admin {
			return nil, ErrAdministrator
		}
	}
	body, err := json.Marshal(map[string]string{"user_id": who.ID, "email": who.Email, "reason": reason, "actor_id": by.ID})
	if err != nil {
		return nil, err
	}
	err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := do(ctx); err != nil {
			return err
		}
		_, err := u.Audit.CreateAuditTrail(ctx, uuid.NewString(), who.TenantID, entry, by.ID, "User", "", "", string(body))
		return err
	})
	if err != nil {
		return nil, err
	}
	// EndSessions already stops old sessions being refreshed; this also takes
	// them off the list. Redis being away must not undo the change.
	if entry != "STAFF_RESTORED" {
		if err := u.Sessions.RevokeAllUserSessions(ctx, who.ID); err != nil {
			u.Logger.Error("sessions left in the store, they can no longer be refreshed", slog.String("user_id", who.ID), slog.String("error", err.Error()))
		}
	}
	return u.Users.GetByID(ctx, who.ID)
}
