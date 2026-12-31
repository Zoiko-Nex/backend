package message

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/mailer"

	"github.com/zoiko/zoikonex/packages/platform/piivault"
	dom "zoikonex/customer-account/internal/domain/message"
)

// FailedAlert marks a message that will not be tried again by itself, so a
// log-based alert can match it.
const FailedAlert = "CUSTOMER_MESSAGE_NOT_SENT"

// Request asks for one message. Asking again with the same reference is safe: it
// answers how the first one stands and never sends a second.
func (u *Usecase) Request(ctx context.Context, m dom.Message) (*dom.Message, error) {
	k, err := dom.KindOf(m.Kind)
	if err != nil {
		return nil, err
	}
	if m.Reference = strings.TrimSpace(m.Reference); m.Reference == "" || len(m.Reference) > 255 {
		return nil, dom.Invalid("reference must be 1 to 255 characters")
	}
	if _, err := m.Facts.Values(k, "en-US", "-"); err != nil {
		return nil, err
	}
	if k.Attachment != "" && uuid.Validate(m.Facts.BillID) != nil {
		return nil, dom.Invalid("bill_id must be a UUID for %s", k.Code)
	}
	if k.Attachment == dom.CreditNotePDF && uuid.Validate(m.Facts.NoteID) != nil {
		return nil, dom.Invalid("note_id must be a UUID for %s", k.Code)
	}
	m.Channel = dom.ChannelEmail
	out := &m
	err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		t, err := u.Repo.Target(ctx, m.TenantID, m.BrandID, m.AccountID)
		if err != nil {
			return err
		}
		m.CustomerID, m.NextAttempt = t.CustomerID, u.Now().UTC()
		stop, _, _, err := u.stop(ctx, &m, t)
		if err != nil {
			return err
		}
		m.Status, m.Reason = dom.Queued, ""
		if stop != "" {
			m.Status, m.Reason = dom.NotSent, stop
		}
		added, err := u.Repo.Add(ctx, &m)
		if err != nil || added {
			return err
		}
		old, err := u.Repo.ByReference(ctx, m.TenantID, m.Reference)
		if err != nil {
			return err
		}
		out = old
		if old.Kind != m.Kind || old.AccountID != m.AccountID || old.BrandID != m.BrandID {
			return fmt.Errorf("%w: this reference belongs to another message", dom.ErrConflict)
		}
		switch old.Status {
		case dom.Accepted, dom.Sending:
			return nil
		case dom.NotSent:
			// What stood in the way may be gone.
			old.Status, old.Reason, old.NextAttempt, old.Attempts = m.Status, m.Reason, m.NextAttempt, 0
		}
		// Not sent yet, so it must carry today's facts when it goes.
		old.Facts = m.Facts
		return u.Repo.Save(ctx, old)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// stop says why a message may not be sent now, or gives the sender and wording
// to send it with. The customer's safety is looked at first.
func (u *Usecase) stop(ctx context.Context, m *dom.Message, t *dom.Target) (string, *dom.Settings, *dom.Template, error) {
	if why := t.Stop(); why != "" {
		return why, nil, nil, nil
	}
	if !u.Ready() {
		return dom.MailNotSetUp, nil, nil, nil
	}
	s, err := u.Repo.Settings(ctx, m.TenantID, m.BrandID, false)
	if err != nil {
		return "", nil, nil, err
	}
	if !s.Ready() {
		return dom.SenderNotReady, nil, nil, nil
	}
	// The customer's own language first. A message about their service is never
	// held back because nobody wrote it in that language yet.
	for _, locale := range []string{t.Locale, s.Locale} {
		if locale == "" {
			continue
		}
		w, err := u.Repo.InForce(ctx, m.TenantID, m.BrandID, m.Kind, locale)
		if err != nil {
			return "", nil, nil, err
		}
		if w != nil {
			return "", s, w, nil
		}
	}
	return dom.NoTemplate, nil, nil, nil
}

func (u *Usecase) Messages(ctx context.Context, tenantID string, f dom.Filter) ([]dom.Message, error) {
	return u.Repo.Messages(ctx, tenantID, f)
}

// Detail is one message with every try and, once it was sent, what it said.
type Detail struct {
	dom.Message
	Text  *dom.Text     `json:"text,omitempty"`
	Tries []dom.Attempt `json:"tries"`
}

func (u *Usecase) Message(ctx context.Context, tenantID, id string) (*Detail, error) {
	m, err := u.Repo.Message(ctx, tenantID, id, false)
	if err != nil {
		return nil, err
	}
	d := &Detail{Message: *m}
	if d.Tries, err = u.Repo.Attempts(ctx, tenantID, id); err != nil {
		return nil, err
	}
	if m.TemplateID != "" {
		w, err := u.Repo.Template(ctx, tenantID, m.TemplateID, false)
		if err != nil {
			return nil, err
		}
		if d.Text, err = text(m, w); err != nil {
			return nil, err
		}
	}
	return d, nil
}

func text(m *dom.Message, w *dom.Template) (*dom.Text, error) {
	k, err := dom.KindOf(m.Kind)
	if err != nil {
		return nil, err
	}
	v, err := m.Facts.Values(k, w.Locale, m.SenderName)
	if err != nil {
		return nil, err
	}
	x := w.Fill(v)
	return &x, nil
}

// Resend sends a message again because a person asks for it, for example when
// the customer says it never came.
func (u *Usecase) Resend(ctx context.Context, who Who, id, reason string) (*dom.Message, error) {
	if reason = strings.TrimSpace(reason); reason == "" || who.Actor == "" {
		return nil, dom.Invalid("a signed-in person and a reason are required")
	}
	var m *dom.Message
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) (err error) {
		if m, err = u.Repo.Message(ctx, who.TenantID, id, true); err != nil {
			return err
		}
		if m.Status == dom.Queued || m.Status == dom.Sending {
			return fmt.Errorf("%w: it is already on its way", dom.ErrConflict)
		}
		t, err := u.Repo.Target(ctx, m.TenantID, m.BrandID, m.AccountID)
		if err != nil {
			return err
		}
		why, _, _, err := u.stop(ctx, m, t)
		if err != nil {
			return err
		}
		if why != "" {
			return fmt.Errorf("%w: it cannot be sent now: %s", dom.ErrConflict, why)
		}
		if _, err := u.record(ctx, "CustomerMessage", m.ID, "MessageResent", m.TenantID, m.BrandID, map[string]any{
			"message_id": m.ID, "kind": m.Kind, "account_id": m.AccountID, "previous_status": m.Status, "actor": who.Actor, "reason": reason}); err != nil {
			return err
		}
		m.Status, m.Reason, m.Attempts, m.NextAttempt, m.ResentBy, m.ResendWhy = dom.Queued, "", 0, u.Now().UTC(), who.Actor, reason
		return u.Repo.Save(ctx, m)
	})
	if err != nil {
		return nil, err
	}
	return m, nil
}

// ─── The sender ──────────────────────────────────────────────────────────────

// Start sends what is due now and then every interval until ctx ends.
func (u *Usecase) Start(ctx context.Context, every time.Duration, logger *slog.Logger) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if err := u.Work(ctx, logger); err != nil && ctx.Err() == nil {
			logger.Error("customer messages: the queue could not be worked; it is tried again", slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Work settles interrupted messages, then sends everything that is due.
func (u *Usecase) Work(ctx context.Context, logger *slog.Logger) error {
	for {
		var m *dom.Message
		err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) (err error) {
			if m, err = u.Repo.Interrupted(ctx, u.Now().UTC().Add(-dom.ClaimLimit)); err != nil || m == nil {
				return err
			}
			return u.settle(ctx, m, dom.Unknown, dom.Interrupted)
		})
		if err != nil {
			return err
		}
		if m == nil {
			break
		}
		warn(logger, m)
	}
	for ctx.Err() == nil {
		m, err := u.Repo.Claim(ctx, u.Now().UTC())
		if err != nil || m == nil {
			return err
		}
		outcome, reason := u.send(ctx, m)
		// The message may have left, so the result is kept even while stopping.
		save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		err = u.Tx.WithinTransaction(save, func(ctx context.Context) error { return u.settle(ctx, m, outcome, reason) })
		cancel()
		if err != nil {
			return fmt.Errorf("message %s: the result %s was not saved: %w", m.ID, outcome, err)
		}
		warn(logger, m)
	}
	return ctx.Err()
}

func warn(logger *slog.Logger, m *dom.Message) {
	if m.Status == dom.Failed || m.Status == dom.Unknown {
		logger.Error("a customer message needs a person", slog.String("alert", FailedAlert), slog.String("tenant_id", m.TenantID),
			slog.String("brand_id", m.BrandID), slog.String("message_id", m.ID), slog.String("kind", m.Kind),
			slog.String("status", m.Status), slog.String("reason", m.Reason))
	}
}

// send makes one try. Everything is looked up again: since the message was
// queued the customer may have been erased, or a safety hold placed.
func (u *Usecase) send(ctx context.Context, m *dom.Message) (outcome, reason string) {
	const internal = "INTERNAL_ERROR"
	m.TemplateID, m.Recipient, m.ProviderRef = "", "", ""
	t, err := u.Repo.Target(ctx, m.TenantID, m.BrandID, m.AccountID)
	if err != nil {
		return dom.Retry, internal
	}
	why, s, w, err := u.stop(ctx, m, t)
	switch {
	case err != nil:
		return dom.Retry, internal
	case why != "":
		return dom.NotSent, why
	}
	fields, err := u.Vault.Read(ctx, m.TenantID, t.EmailToken, piivault.PurposeServiceMessage)
	switch {
	case errors.Is(err, piivault.ErrErased):
		return dom.NotSent, dom.Erased
	case err != nil:
		return dom.Retry, dom.VaultDown
	case fields["email"] == "":
		return dom.NotSent, dom.NoVerifiedEmail
	}
	m.TemplateID, m.SenderName, m.Recipient = w.ID, s.SenderName, t.Masked
	x, err := text(m, w)
	if err != nil {
		return dom.Failed, internal
	}
	file, err := u.attachment(ctx, m)
	switch {
	case errors.Is(err, dom.ErrNotFound):
		return dom.NotSent, dom.BillGone
	case err != nil:
		return dom.Retry, dom.BillUnreachable // it never leaves without its file
	}
	m.ProviderRef = messageID(uuid.NewString(), s)
	letter := u.mail(s, fields["email"], m.ProviderRef, *x)
	letter.Attachment = file
	err = u.Mail.SendMessage(ctx, letter)
	switch {
	case err == nil:
		return dom.Accepted, ""
	case errors.Is(err, mailer.ErrRefused):
		return dom.Failed, mailReason(err)
	case errors.Is(err, mailer.ErrOutcomeUnknown):
		return dom.Unknown, mailReason(err)
	}
	return dom.Retry, mailReason(err)
}

// attachment is the file that goes with the message, or nil when its kind has none.
func (u *Usecase) attachment(ctx context.Context, m *dom.Message) (*mailer.Attachment, error) {
	k, err := dom.KindOf(m.Kind)
	if err != nil || k.Attachment == "" {
		return nil, err
	}
	if u.Bills == nil {
		return nil, errors.New("the billing service is not set")
	}
	number := m.Facts.InvoiceNumber
	read := func() ([]byte, error) { return u.Bills.PDF(ctx, m.TenantID, m.Facts.BillID) }
	if k.Attachment == dom.CreditNotePDF {
		number = m.Facts.NoteNumber
		read = func() ([]byte, error) { return u.Bills.CreditNotePDF(ctx, m.TenantID, m.Facts.BillID, m.Facts.NoteID) }
	}
	pdf, err := read()
	if err != nil {
		return nil, err
	}
	return &mailer.Attachment{Name: number + ".pdf", ContentType: "application/pdf", Body: pdf}, nil
}

// settle saves how a try ended, with its line in the log and its event.
func (u *Usecase) settle(ctx context.Context, m *dom.Message, outcome, reason string) error {
	a := m.Outcome(outcome, reason, u.Now().UTC())
	if err := u.Repo.AddAttempt(ctx, m, a); err != nil {
		return err
	}
	if err := u.Repo.Save(ctx, m); err != nil {
		return err
	}
	name := map[string]string{dom.Accepted: "MessageAccepted", dom.Failed: "MessageFailed", dom.Unknown: "MessageOutcomeUnknown"}[a.Outcome]
	if name == "" {
		return nil
	}
	return u.event(ctx, "CustomerMessage", m.ID, name, m.TenantID, m.BrandID, map[string]any{"message_id": m.ID, "kind": m.Kind,
		"channel": m.Channel, "account_id": m.AccountID, "customer_id": m.CustomerID, "reference": m.Reference, "status": m.Status,
		"reason": m.Reason, "template_id": m.TemplateID, "provider_reference": m.ProviderRef, "attempts": m.Attempts})
}
