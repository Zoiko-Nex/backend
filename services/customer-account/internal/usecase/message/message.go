// Package message keeps each brand's sender and wording, and sends the messages
// other services ask for (closure items #20 and #21).
package message

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
	"github.com/zoiko/zoikonex/packages/platform/mailer"

	"zoikonex/customer-account/internal/domain/emailcode"
	dom "zoikonex/customer-account/internal/domain/message"
	"zoikonex/customer-account/internal/domain/outbox"
	"zoikonex/customer-account/internal/repository/piivault"
	"zoikonex/customer-account/internal/repository/postgres"
)

const producer = "customer-account"

var (
	ErrEvidenceUnavailable = errors.New("the evidence ledger could not record this change")
	// ErrMailNotSent: the test email or the code did not leave.
	ErrMailNotSent = errors.New("the email could not be sent")
)

// Vault reads the customer's email address.
type Vault interface {
	Read(ctx context.Context, tenantID, token, purpose string) (map[string]string, error)
}

// Bills reads the PDF of an issued bill. It answers domain ErrNotFound when the
// bill cannot be sent, for example because it was cancelled.
type Bills interface {
	PDF(ctx context.Context, tenantID, billID string) ([]byte, error)
}

type Deps struct {
	Repo     dom.Repository
	Vault    Vault                 // nil: no message can be sent
	Mail     mailer.Sender         // nil: no message can be sent
	Bills    Bills                 // nil: no bill can be sent
	Evidence evidenceclient.Client // nil: no sender or wording can be changed
	Outbox   outbox.OutboxRepository
	Tx       postgres.TxManager
	Now      func() time.Time
}

type Usecase struct{ Deps }

func New(d Deps) *Usecase {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Usecase{Deps: d}
}

// Ready reports whether this server can send.
func (u *Usecase) Ready() bool { return u.Mail != nil && u.Vault != nil }

// Who is acting. A super admin approves alone; for anyone else the brand's
// second-person setting applies.
type Who struct {
	TenantID, Actor string
	Email           string // where the actor's test emails go
	SuperAdmin      bool
}

// event queues an event in the caller's transaction.
func (u *Usecase) event(ctx context.Context, aggregate, id, name, tenantID, brandID string, more map[string]any) error {
	more["tenant_id"], more["brand_id"], more["occurred_at"] = tenantID, brandID, u.Now().UTC().Format(time.RFC3339Nano)
	body, err := json.Marshal(more)
	if err != nil {
		return err
	}
	// The outbox takes the tenant from the context; the sender has none in it.
	ctx = context.WithValue(ctx, postgres.TenantIDKey, tenantID)
	return u.Outbox.Create(ctx, &outbox.Outbox{AggregateType: aggregate, AggregateID: id, EventType: name, PayloadJSON: string(body), Status: "PENDING"})
}

// record writes the fact to the Evidence Ledger, then queues its event. Without
// the ledger the change does not happen.
func (u *Usecase) record(ctx context.Context, aggregate, id, name, tenantID, brandID string, more map[string]any) (string, error) {
	fact := map[string]any{"event_type": name}
	for k, v := range more {
		fact[k] = v
	}
	evidenceID, err := evidenceclient.Record(ctx, u.Evidence, &evidenceclient.AppendRequest{AggregateType: aggregate, AggregateID: id,
		ProducerService: producer, OccurredAt: u.Now().UTC(), Payload: fact, CorrelationID: postgres.GetCorrelationID(ctx), TenantID: tenantID, BrandID: brandID})
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrEvidenceUnavailable, err)
	}
	more["evidence_id"] = evidenceID
	return evidenceID, u.event(ctx, aggregate, id, name, tenantID, brandID, more)
}

// ─── Sender ──────────────────────────────────────────────────────────────────

func (u *Usecase) Settings(ctx context.Context, tenantID, brandID string) (*dom.Settings, error) {
	s, err := u.Repo.Settings(ctx, tenantID, brandID, false)
	if err == nil && s == nil {
		return nil, dom.ErrNotFound
	}
	return s, err
}

// SaveSettings stores a brand's sender. A new reply address must be confirmed
// again before anything is sent.
func (u *Usecase) SaveSettings(ctx context.Context, s dom.Settings) (*dom.Settings, error) {
	if err := s.Check(); err != nil {
		return nil, err
	}
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		old, err := u.Repo.Settings(ctx, s.TenantID, s.BrandID, true)
		if err != nil {
			return err
		}
		s.VerifiedAt, s.VerifiedBy = nil, ""
		if s.SameAddress(old) {
			s.VerifiedAt, s.VerifiedBy = old.VerifiedAt, old.VerifiedBy
		}
		if s.EvidenceID, err = u.record(ctx, "MessageSettings", s.BrandID, "MessageSettingsSaved", s.TenantID, s.BrandID, map[string]any{
			"sender_name": s.SenderName, "reply_address": s.ReplyAddress, "send_from_reply_address": s.SendFromReply, "locale": s.Locale,
			"second_person_required": s.SecondPerson, "confirmed": s.VerifiedAt != nil, "actor": s.UpdatedBy, "reason": s.Reason,
			"previous_version": s.Version}); err != nil {
			return err
		}
		return u.Repo.SaveSettings(ctx, &s)
	})
	return &s, err
}

// SendCode emails a code to the brand's reply address, exactly the way its
// messages will leave. Entering it proves that the brand reads replies and that
// the mail server lets it send this way.
func (u *Usecase) SendCode(ctx context.Context, tenantID, brandID string) error {
	if u.Mail == nil {
		return fmt.Errorf("%w: no mail server is set", ErrMailNotSent)
	}
	code, hash, err := emailcode.New()
	if err != nil {
		return err
	}
	var s *dom.Settings
	err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if s, err = u.Repo.Settings(ctx, tenantID, brandID, true); err != nil {
			return err
		}
		switch {
		case s == nil:
			return dom.ErrNotFound
		case s.Ready():
			return fmt.Errorf("%w: this address is already confirmed", dom.ErrConflict)
		case s.CodeSentAt != nil && u.Now().Sub(*s.CodeSentAt) < emailcode.Interval:
			return dom.ErrTooSoon
		}
		return u.Repo.SaveCode(ctx, s, hash, u.Now().UTC())
	})
	if err != nil {
		return err
	}
	return u.toStaff(ctx, s, s.ReplyAddress, dom.Text{Subject: "Your confirmation code", Body: emailcode.Text(code)})
}

// Verify checks the code. A wrong try is counted even though it fails.
func (u *Usecase) Verify(ctx context.Context, who Who, brandID, code string) (*dom.Settings, error) {
	hash, err := u.Repo.UseCodeAttempt(ctx, who.TenantID, brandID, u.Now().UTC())
	if err != nil {
		return nil, err
	}
	if !emailcode.Matches(hash, code) {
		return nil, dom.ErrWrongCode
	}
	err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		s, err := u.Repo.Settings(ctx, who.TenantID, brandID, true)
		if err != nil {
			return err
		}
		if s == nil {
			return dom.ErrNotFound
		}
		id, err := u.record(ctx, "MessageSettings", brandID, "MessageSenderConfirmed", who.TenantID, brandID, map[string]any{
			"reply_address": s.ReplyAddress, "send_from_reply_address": s.SendFromReply, "actor": who.Actor})
		if err != nil {
			return err
		}
		return u.Repo.MarkVerified(ctx, s, hash, who.Actor, id, u.Now().UTC())
	})
	if err != nil {
		return nil, err
	}
	return u.Settings(ctx, who.TenantID, brandID)
}

func (u *Usecase) mail(s *dom.Settings, to, messageID string, x dom.Text) mailer.Message {
	m := mailer.Message{To: to, Subject: x.Subject, Text: x.Body, HTML: x.HTML(), FromName: s.SenderName, ReplyTo: s.ReplyAddress, MessageID: messageID}
	if s.SendFromReply {
		m.FromAddress = s.ReplyAddress
	}
	return m
}

func (u *Usecase) toStaff(ctx context.Context, s *dom.Settings, to string, x dom.Text) error {
	if err := u.Mail.SendMessage(ctx, u.mail(s, to, messageID(uuid.NewString(), s), x)); err != nil {
		return fmt.Errorf("%w: %s", ErrMailNotSent, mailReason(err))
	}
	return nil
}

// messageID is unique to one try. The part after @ only has to be a domain.
func messageID(id string, s *dom.Settings) string {
	return id + s.ReplyAddress[strings.LastIndex(s.ReplyAddress, "@"):]
}

// ─── Wording ─────────────────────────────────────────────────────────────────

func (u *Usecase) AddTemplate(ctx context.Context, t dom.Template) (*dom.Template, error) {
	t.Channel = dom.ChannelEmail
	if err := t.Check(); err != nil {
		return nil, err
	}
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.Repo.AddTemplate(ctx, &t); err != nil {
			return err
		}
		return u.event(ctx, "MessageTemplate", t.ID, "MessageTemplateDrafted", t.TenantID, t.BrandID, wording(&t, t.CreatedBy))
	})
	return &t, err
}

func wording(t *dom.Template, actor string) map[string]any {
	return map[string]any{"template_id": t.ID, "kind": t.Kind, "channel": t.Channel, "locale": t.Locale, "template_version": t.Version,
		"subject": t.Subject, "body": t.Body, "status": t.Status, "created_by": t.CreatedBy, "actor": actor, "note": t.Note}
}

func (u *Usecase) Templates(ctx context.Context, tenantID string, f dom.Filter) ([]dom.Template, error) {
	return u.Repo.Templates(ctx, tenantID, f)
}

// Preview shows a wording with example facts, as the customer would read it.
func (u *Usecase) Preview(ctx context.Context, tenantID, id string) (*dom.Template, *dom.Text, error) {
	t, err := u.Repo.Template(ctx, tenantID, id, false)
	if err != nil {
		return nil, nil, err
	}
	s, err := u.Repo.Settings(ctx, tenantID, t.BrandID, false)
	if err != nil {
		return nil, nil, err
	}
	if s == nil {
		return t, nil, nil // no sender name to show yet
	}
	x, err := example(t, s)
	return t, x, err
}

func example(t *dom.Template, s *dom.Settings) (*dom.Text, error) {
	k, err := dom.KindOf(t.Kind)
	if err != nil {
		return nil, err
	}
	v, err := dom.Example().Values(k, t.Locale, s.SenderName)
	if err != nil {
		return nil, err
	}
	x := t.Fill(v)
	return &x, nil
}

// Test emails the wording with example facts to the person asking, and to nobody
// else. Only a tested wording can be approved.
func (u *Usecase) Test(ctx context.Context, who Who, id string) (*dom.Template, error) {
	switch {
	case who.Email == "":
		return nil, dom.Invalid("your sign-in has no email address to send the test to")
	case u.Mail == nil:
		return nil, fmt.Errorf("%w: no mail server is set", ErrMailNotSent)
	}
	t, err := u.Repo.Template(ctx, who.TenantID, id, false)
	if err != nil {
		return nil, err
	}
	s, err := u.Repo.Settings(ctx, who.TenantID, t.BrandID, false)
	if err != nil {
		return nil, err
	}
	if !s.Ready() {
		return nil, dom.ErrNotReady
	}
	x, err := example(t, s)
	if err != nil {
		return nil, err
	}
	x.Subject = "[Test] " + x.Subject
	if err := u.toStaff(ctx, s, who.Email, *x); err != nil {
		return nil, err
	}
	return u.change(ctx, who, id, func(_ context.Context, t *dom.Template) (string, error) {
		if t.Status != dom.Draft {
			return "", nil // only looked at again
		}
		now := u.Now().UTC()
		t.TestedBy, t.TestedAt = who.Actor, &now
		return "", nil
	})
}

// Approve puts the wording in force in place of the one before it.
func (u *Usecase) Approve(ctx context.Context, who Who, id, note string) (*dom.Template, error) {
	return u.change(ctx, who, id, func(ctx context.Context, t *dom.Template) (string, error) {
		switch {
		case t.Status != dom.Draft:
			return "", fmt.Errorf("%w: this wording is %s", dom.ErrConflict, strings.ToLower(t.Status))
		case t.TestedAt == nil:
			return "", fmt.Errorf("%w: send yourself a test email of this wording first", dom.ErrConflict)
		}
		s, err := u.Repo.Settings(ctx, t.TenantID, t.BrandID, true)
		if err != nil {
			return "", err
		}
		if s == nil {
			return "", dom.ErrNotReady
		}
		if s.SecondPerson && !who.SuperAdmin && who.Actor == t.CreatedBy {
			return "", dom.ErrSecondPerson
		}
		old, err := u.Repo.InForce(ctx, t.TenantID, t.BrandID, t.Kind, t.Locale)
		if err != nil {
			return "", err
		}
		if old != nil {
			if old.Version > t.Version {
				return "", fmt.Errorf("%w: version %d is newer and in force", dom.ErrConflict, old.Version)
			}
			old.Status = dom.Replaced
			if err := u.Repo.SaveTemplate(ctx, old); err != nil {
				return "", err
			}
		}
		t.Status, t.Note = dom.Approved, note
		return "MessageTemplateApproved", nil
	})
}

// Reject turns down a draft. Withdraw takes a wording out of force: its messages
// are then not sent until another is approved.
func (u *Usecase) Reject(ctx context.Context, who Who, id, note string) (*dom.Template, error) {
	return u.end(ctx, who, id, note, dom.Draft, dom.Rejected, "MessageTemplateRejected")
}

func (u *Usecase) Withdraw(ctx context.Context, who Who, id, note string) (*dom.Template, error) {
	return u.end(ctx, who, id, note, dom.Approved, dom.Withdrawn, "MessageTemplateWithdrawn")
}

func (u *Usecase) end(ctx context.Context, who Who, id, note, from, to, event string) (*dom.Template, error) {
	if note = strings.TrimSpace(note); note == "" {
		return nil, dom.Invalid("reason is required")
	}
	return u.change(ctx, who, id, func(_ context.Context, t *dom.Template) (string, error) {
		if t.Status != from {
			return "", fmt.Errorf("%w: this wording is %s", dom.ErrConflict, strings.ToLower(t.Status))
		}
		t.Status, t.Note = to, note
		return event, nil
	})
}

// change locks the wording, applies fn and saves. When fn names an event it is a
// decision: recorded with who took it.
func (u *Usecase) change(ctx context.Context, who Who, id string, fn func(context.Context, *dom.Template) (string, error)) (*dom.Template, error) {
	if who.Actor == "" {
		return nil, dom.Invalid("a signed-in person is required")
	}
	var t *dom.Template
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) (err error) {
		if t, err = u.Repo.Template(ctx, who.TenantID, id, true); err != nil {
			return err
		}
		event, err := fn(ctx, t)
		if err != nil {
			return err
		}
		if event != "" {
			now := u.Now().UTC()
			t.DecidedBy, t.DecidedAt = who.Actor, &now
			if t.EvidenceID, err = u.record(ctx, "MessageTemplate", t.ID, event, t.TenantID, t.BrandID, wording(t, who.Actor)); err != nil {
				return err
			}
		}
		return u.Repo.SaveTemplate(ctx, t)
	})
	if err != nil {
		return nil, err
	}
	return t, nil
}

func mailReason(err error) string {
	if c := mailer.ReplyCode(err); c > 0 {
		return fmt.Sprintf("MAIL_SERVER_ANSWERED_%d", c)
	}
	if errors.Is(err, mailer.ErrOutcomeUnknown) {
		return dom.NoAnswer
	}
	return dom.Unreachable
}

var _ Vault = (*piivault.Client)(nil)
