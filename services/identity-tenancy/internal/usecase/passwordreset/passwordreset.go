// Package passwordreset sends a staff member a link to choose a password, and
// takes the new one from whoever holds that link.
package passwordreset

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/mailer"
	"golang.org/x/crypto/bcrypt"

	"zoikonex/identity-tenancy/internal/domain/audit"
	dom "zoikonex/identity-tenancy/internal/domain/passwordreset"
	"zoikonex/identity-tenancy/internal/domain/user"
	"zoikonex/identity-tenancy/internal/mailtemplates"
	"zoikonex/identity-tenancy/internal/repository/postgres"
)

// mailTimeout leaves an administrator's request time to be answered: the HTTP
// server gives up after 10 seconds.
const mailTimeout = 8 * time.Second

// backgroundLimit is how many requests are worked on at once.
const backgroundLimit = 8

type Credentials interface {
	CheckReuse(ctx context.Context, identityID, password string) error
	UpdatePassword(ctx context.Context, identityID, newHash string) error
}

type SecondFactor interface {
	IsEnrolled(ctx context.Context, identityID string) (bool, error)
	StepUp(ctx context.Context, identityID, tenantID, purpose, code string) error
	CancelChallenges(ctx context.Context, identityID string) error
}

type Sessions interface {
	RevokeAllUserSessions(ctx context.Context, userID string) error
}

type AuditLog interface {
	CreateAuditTrail(ctx context.Context, id, tenantID, eventType, actorID, actorType, ip, ua, payload string) (*audit.AuditTrail, error)
}

type Users interface {
	GetByID(ctx context.Context, id string) (*user.User, error)
	GetByEmail(ctx context.Context, tenantID, email string) (*user.User, error)
}

// Deps is what the usecase works with. BaseURL is the site the links open;
// empty, or MailReady false, and no link is sent.
type Deps struct {
	Repo      dom.Repository
	Users     Users
	Creds     Credentials
	MFA       SecondFactor
	Sessions  Sessions
	Outbox    audit.OutboxRepository
	Audit     AuditLog
	Tx        postgres.TxManager
	Mail      mailer.Mailer
	MailReady bool
	BaseURL   string
	SetupTTL  time.Duration
	Logger    *slog.Logger
}

type Usecase struct {
	Deps
	slots chan struct{}
	wg    sync.WaitGroup
}

func New(d Deps) *Usecase {
	d.BaseURL = strings.TrimRight(strings.TrimSpace(d.BaseURL), "/")
	return &Usecase{Deps: d, slots: make(chan struct{}, backgroundLimit)}
}

// Ready reports whether links can be emailed at all.
func (u *Usecase) Ready() bool { return u != nil && u.MailReady && u.BaseURL != "" }

// Wait returns when the emails being sent are done.
func (u *Usecase) Wait() { u.wg.Wait() }

// Request handles "forgot password". It works after the caller has been
// answered, so neither the answer nor its timing tells whether the account
// exists. False: too busy, nothing was started.
func (u *Usecase) Request(ctx context.Context, tenantID, email string) bool {
	return u.background(ctx, func(ctx context.Context) {
		who, err := u.Users.GetByEmail(ctx, tenantID, email)
		if err != nil {
			u.Logger.Error("password reset: account lookup failed", slog.String("tenant_id", tenantID), slog.String("error", err.Error()))
			return
		}
		if who == nil {
			return
		}
		switch err := u.Send(ctx, who, dom.KindReset, who.ID); {
		case err == nil:
		case errors.Is(err, dom.ErrTooMany), errors.Is(err, dom.ErrNoAccount):
			u.Logger.Info("password reset: no link sent", slog.String("user_id", who.ID), slog.String("reason", err.Error()))
		default:
			u.Logger.Error("password reset: no link sent", slog.String("user_id", who.ID), slog.String("error", err.Error()))
		}
	})
}

func (u *Usecase) background(ctx context.Context, work func(context.Context)) bool {
	select {
	case u.slots <- struct{}{}:
	default:
		return false
	}
	u.wg.Add(1)
	go func() {
		defer func() { <-u.slots; u.wg.Done() }()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		work(ctx)
	}()
	return true
}

// Send emails one person a link. actorID is who asked: the person, or an
// administrator, who never sees the link.
func (u *Usecase) Send(ctx context.Context, who *user.User, kind, actorID string) error {
	if !u.Ready() {
		return dom.ErrNotReady
	}
	if who == nil || who.Status != user.UserStateActive || who.CredentialID == "" {
		return dom.ErrNoAccount
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	token := hex.EncodeToString(raw)
	now, ttl := time.Now().UTC(), dom.TTL
	if kind == dom.KindSetup {
		ttl = u.SetupTTL
	}
	r := &dom.Reset{ID: uuid.NewString(), TenantID: who.TenantID, BrandID: who.BrandID, UserID: who.ID, Kind: kind,
		TokenHash: hash(token), Status: dom.StatusPending, ExpiresAt: now.Add(ttl), CreatedAt: now, CreatedBy: actorID}
	ctx = context.WithValue(ctx, postgres.TenantIDKey, who.TenantID)
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		sent, err := u.Repo.CountSince(ctx, who.ID, now.Add(-dom.TTL))
		if err != nil {
			return err
		}
		if sent >= dom.MaxLinks {
			return dom.ErrTooMany
		}
		if err := u.Repo.Create(ctx, r); err != nil {
			return err
		}
		return u.record(ctx, r, "identity.password_reset.requested.v1", "PASSWORD_RESET_REQUESTED", actorID)
	})
	if err != nil {
		return err
	}
	// After '#', so the token never reaches a server log or another site.
	link := u.BaseURL + "/set-password#token=" + token
	subject, html, text := mailtemplates.PasswordLinkEmail(who.FullName, who.Email, link, kind == dom.KindSetup, ttl)
	mailCtx, cancel := context.WithTimeout(ctx, mailTimeout)
	defer cancel()
	if err := u.Mail.Send(mailCtx, who.Email, subject, html, text); err != nil && !errors.Is(err, mailer.ErrOutcomeUnknown) {
		// The server's own text can repeat the address, so only its code is kept.
		u.Logger.Error("password link not delivered", slog.String("user_id", who.ID), slog.Int("smtp_code", mailer.ReplyCode(err)))
		if err := u.Repo.MarkFailed(ctx, r.ID); err != nil {
			u.Logger.Error("password link not marked failed", slog.String("reset_id", r.ID), slog.String("error", err.Error()))
		}
		return dom.ErrNotSent
	}
	return nil
}

// Link is what the holder of a link may know before choosing a password.
type Link struct {
	TenantID, Email string
	NeedsCode       bool
}

// Check says whether a link still works. It does not use it up.
func (u *Usecase) Check(ctx context.Context, token string) (*Link, error) {
	_, who, err := u.open(ctx, token)
	if err != nil {
		return nil, err
	}
	enrolled, err := u.MFA.IsEnrolled(ctx, who.ID)
	if err != nil {
		return nil, err
	}
	return &Link{TenantID: who.TenantID, Email: who.Email, NeedsCode: enrolled}, nil
}

func (u *Usecase) open(ctx context.Context, token string) (*dom.Reset, *user.User, error) {
	r, err := u.Repo.GetByTokenHash(ctx, hash(token))
	if err != nil {
		return nil, nil, err
	}
	if !r.Usable(time.Now()) {
		return nil, nil, dom.ErrLinkInvalid
	}
	who, err := u.Users.GetByID(ctx, r.UserID)
	if err != nil {
		return nil, nil, err
	}
	if who == nil || who.Status != user.UserStateActive {
		return nil, nil, dom.ErrLinkInvalid
	}
	return r, who, nil
}

// Confirm sets the new password and ends every session of that person. The
// emailed link is one factor: with an authenticator set up, its code (or a
// recovery code) is needed too, or a stolen mailbox would be enough.
func (u *Usecase) Confirm(ctx context.Context, token, password, code string) (*Link, error) {
	if err := user.CheckNewPassword(password); err != nil {
		return nil, err
	}
	r, who, err := u.open(ctx, token)
	if err != nil {
		return nil, err
	}
	// Before the code, so that a refused password does not use up a recovery code.
	if err := u.Creds.CheckReuse(ctx, who.ID, password); err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, postgres.TenantIDKey, who.TenantID)
	enrolled, err := u.MFA.IsEnrolled(ctx, who.ID)
	if err != nil {
		return nil, err
	}
	if enrolled {
		if strings.TrimSpace(code) == "" {
			return nil, dom.ErrCodeNeeded
		}
		// In its own transaction, so that a wrong code counts.
		if err := u.MFA.StepUp(ctx, who.ID, who.TenantID, "password-reset", code); err != nil {
			return nil, err
		}
	}
	newHash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		taken, err := u.Repo.Use(ctx, r, time.Now().UTC())
		if err != nil {
			return err
		}
		if !taken {
			return dom.ErrLinkInvalid
		}
		if err := u.Creds.UpdatePassword(ctx, who.ID, string(newHash)); err != nil {
			return err
		}
		if err := u.MFA.CancelChallenges(ctx, who.ID); err != nil {
			return err
		}
		return u.record(ctx, r, "identity.password_reset.completed.v1", "PASSWORD_RESET_COMPLETED", who.ID)
	})
	if err != nil {
		return nil, err
	}
	// UpdatePassword already stops old sessions being refreshed; this also
	// takes them off the list. Redis being away must not undo the reset.
	if err := u.Sessions.RevokeAllUserSessions(ctx, who.ID); err != nil {
		u.Logger.Error("password reset: sessions left in the store, they can no longer be refreshed", slog.String("user_id", who.ID), slog.String("error", err.Error()))
	}
	if u.Ready() && !u.background(ctx, func(ctx context.Context) {
		subject, html, text := mailtemplates.PasswordChangedEmail(who.FullName, who.Email, u.BaseURL+"/password-reset")
		if err := u.Mail.Send(ctx, who.Email, subject, html, text); err != nil {
			u.Logger.Error("password changed notice not delivered", slog.String("user_id", who.ID), slog.Int("smtp_code", mailer.ReplyCode(err)))
		}
	}) {
		u.Logger.Error("password changed notice not sent: too busy", slog.String("user_id", who.ID))
	}
	return &Link{TenantID: who.TenantID, Email: who.Email, NeedsCode: enrolled}, nil
}

// record writes the event and the audit entry in the caller's transaction.
func (u *Usecase) record(ctx context.Context, r *dom.Reset, event, entry, actorID string) error {
	body, err := json.Marshal(map[string]any{"reset_id": r.ID, "tenant_id": r.TenantID, "user_id": r.UserID, "kind": r.Kind, "actor_id": actorID})
	if err != nil {
		return err
	}
	if err := u.Outbox.Create(ctx, &audit.Outbox{AggregateType: "PasswordReset", AggregateID: r.ID, EventType: event, PayloadJSON: string(body), Status: "PENDING"}); err != nil {
		return err
	}
	_, err = u.Audit.CreateAuditTrail(ctx, uuid.NewString(), r.TenantID, entry, actorID, "User", "", "", string(body))
	return err
}

func hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
