// Package oncall runs the on-call rota: staff keep it, and the Checker tells
// the person on duty about an incident until somebody takes it.
package oncall

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"time"

	"github.com/google/uuid"

	dom "zoikonex/integration-ecosystem/internal/domain/oncall"
)

// Texter sends a text message for a tenant that is set up for it.
type Texter interface {
	Ready(ctx context.Context, tenantID string) (bool, error)
	Send(ctx context.Context, tenantID, to, body string) (ref string, err error)
}

// Mailer sends one email (packages/platform/mailer).
type Mailer interface {
	Send(ctx context.Context, to, subject, htmlBody, textBody string) error
}

// Service is what the console does with the rota.
type Service struct {
	repo   dom.Repository
	texter Texter // nil: no text messages
	mailer Mailer // nil: no email
	now    func() time.Time
}

func New(repo dom.Repository, texter Texter, mailer Mailer) *Service {
	return &Service{repo: repo, texter: texter, mailer: mailer, now: time.Now}
}

// working are the channels that can be sent on for this tenant.
func (s *Service) working(ctx context.Context, tenantID string) ([]string, error) {
	out := []string{}
	if s.texter != nil {
		ready, err := s.texter.Ready(ctx, tenantID)
		if err != nil {
			return nil, err
		}
		if ready {
			out = append(out, dom.SMS)
		}
	}
	if s.mailer != nil {
		out = append(out, dom.Email)
	}
	return out, nil
}

// lookAhead is how far the screen shows the rota and its gaps.
const lookAhead = 28 * 24 * time.Hour

// View is everything the on-call screen shows.
type View struct {
	Settings  *dom.Settings `json:"settings"`
	Contacts  []dom.Contact `json:"contacts"`
	Shifts    []dom.Shift   `json:"shifts"`
	Gaps      []dom.Span    `json:"gaps"`
	Channels  []string      `json:"channels"`
	LastRunAt *time.Time    `json:"last_run_at,omitempty"`
	// Running is false when the checker has not run for a minute.
	Running bool `json:"running"`
}

func (s *Service) View(ctx context.Context, tenantID string) (*View, error) {
	v := &View{}
	now := s.now()
	var err error
	if v.Channels, err = s.working(ctx, tenantID); err != nil {
		return nil, err
	}
	set, err := s.repo.Settings(ctx, tenantID)
	if err == nil {
		v.Settings = &set
	} else if !errors.Is(err, dom.ErrNotFound) {
		return nil, err
	}
	if v.Contacts, err = s.repo.Contacts(ctx, tenantID); err != nil {
		return nil, err
	}
	if v.Shifts, err = s.repo.Shifts(ctx, tenantID, now, now.Add(lookAhead)); err != nil {
		return nil, err
	}
	v.Gaps = dom.Gaps(v.Shifts, now, now.Add(7*24*time.Hour))
	if v.LastRunAt, err = s.repo.LastRun(ctx); err != nil {
		return nil, err
	}
	v.Running = v.LastRunAt != nil && now.Sub(*v.LastRunAt) < time.Minute
	return v, nil
}

func (s *Service) PutSettings(ctx context.Context, tenantID string, in dom.Settings, actor string) error {
	if err := in.Check(); err != nil {
		return err
	}
	in.TenantID = tenantID
	contacts, err := s.repo.Contacts(ctx, tenantID)
	if err != nil {
		return err
	}
	if in.RecoveryContactID != "" && !slices.ContainsFunc(contacts, func(c dom.Contact) bool { return c.ContactID == in.RecoveryContactID }) {
		return dom.Invalid("the recovery contact is not on the list of people")
	}
	if in.Enabled {
		now := s.now()
		shifts, err := s.repo.Shifts(ctx, tenantID, now, now.Add(time.Minute))
		if err != nil {
			return err
		}
		working, err := s.working(ctx, tenantID)
		if err != nil {
			return err
		}
		if step, _ := dom.Next(0, shifts, contacts, working, now); step != 1 {
			return fmt.Errorf("%w: somebody with a confirmed phone or email must be on duty at level 1 now", dom.ErrNotReady)
		}
		if in.RecoveryContactID == "" {
			return fmt.Errorf("%w: choose who may decide on a rollback or a stop", dom.ErrNotReady)
		}
	}
	return s.repo.PutSettings(ctx, in, actor)
}

func (s *Service) AddContact(ctx context.Context, tenantID string, c dom.Contact, actor string) (string, error) {
	if err := c.Check(); err != nil {
		return "", err
	}
	return s.repo.AddContact(ctx, tenantID, c, actor)
}

func (s *Service) ChangeContact(ctx context.Context, tenantID string, c dom.Contact, actor string) error {
	if err := c.Check(); err != nil {
		return err
	}
	return s.repo.ChangeContact(ctx, tenantID, c, actor)
}

func (s *Service) RemoveContact(ctx context.Context, tenantID, id, actor string) error {
	return s.repo.RemoveContact(ctx, tenantID, id, actor)
}

func (s *Service) contact(ctx context.Context, tenantID, id string) (dom.Contact, error) {
	all, err := s.repo.Contacts(ctx, tenantID)
	if err != nil {
		return dom.Contact{}, err
	}
	i := slices.IndexFunc(all, func(c dom.Contact) bool { return c.ContactID == id })
	if i < 0 {
		return dom.Contact{}, dom.ErrNotFound
	}
	return all[i], nil
}

// SendCode sends a code to the person's phone or email. Typing it back proves
// that alerts sent there reach them.
func (s *Service) SendCode(ctx context.Context, tenantID, contactID, channel string) error {
	if channel != dom.SMS && channel != dom.Email {
		return dom.Invalid("channel must be SMS or EMAIL")
	}
	working, err := s.working(ctx, tenantID)
	if err != nil {
		return err
	}
	if !slices.Contains(working, channel) {
		return dom.ErrChannelOff
	}
	c, err := s.contact(ctx, tenantID, contactID)
	if err != nil {
		return err
	}
	to := c.Address(channel)
	if to == "" {
		return dom.Invalid("this person has none on that channel")
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return err
	}
	code := fmt.Sprintf("%06d", n.Int64())
	if err := s.repo.SetCode(ctx, tenantID, contactID, channel, to, codeHash(contactID, code)); err != nil {
		return err
	}
	text := "ZoikoNex on-call: your code is " + code + ". It works for 10 minutes. Incident alerts will come to you here."
	if channel == dom.SMS {
		_, err = s.texter.Send(ctx, tenantID, to, text)
	} else {
		err = s.mailer.Send(ctx, to, "Your on-call code", "<p>"+text+"</p>", text)
	}
	if errors.Is(err, dom.ErrRefused) {
		return dom.Invalid("the carrier did not take the text; the phone must be a working line of this brand")
	}
	if err != nil {
		return fmt.Errorf("the code could not be sent: %w", err)
	}
	return nil
}

func codeHash(contactID, code string) string {
	h := sha256.Sum256([]byte(contactID + ":" + code))
	return hex.EncodeToString(h[:])
}

func (s *Service) Confirm(ctx context.Context, tenantID, contactID, channel, code string) error {
	if channel != dom.SMS && channel != dom.Email {
		return dom.Invalid("channel must be SMS or EMAIL")
	}
	return s.repo.Confirm(ctx, tenantID, contactID, channel, codeHash(contactID, code))
}

// AddShifts stores all of the shifts or none.
func (s *Service) AddShifts(ctx context.Context, tenantID string, shifts []dom.Shift, actor string) error {
	if len(shifts) == 0 || len(shifts) > 200 {
		return dom.Invalid("send from 1 to 200 shifts")
	}
	contacts, err := s.repo.Contacts(ctx, tenantID)
	if err != nil {
		return err
	}
	for _, sh := range shifts {
		if err := sh.Check(s.now()); err != nil {
			return err
		}
		i := slices.IndexFunc(contacts, func(c dom.Contact) bool { return c.ContactID == sh.ContactID })
		if i < 0 {
			return dom.Invalid("that person is not on the list")
		}
		if contacts[i].PhoneConfirmedAt == nil && contacts[i].EmailConfirmedAt == nil {
			return dom.ErrUnconfirmed
		}
	}
	return s.repo.AddShifts(ctx, tenantID, shifts, actor)
}

func (s *Service) EndShift(ctx context.Context, tenantID, shiftID, actor string) error {
	if _, err := uuid.Parse(shiftID); err != nil {
		return dom.ErrNotFound
	}
	return s.repo.EndShift(ctx, tenantID, shiftID, actor)
}

// Page is who was told about an incident. ErrNotFound when nobody was.
func (s *Service) Page(ctx context.Context, tenantID, incidentID string) (*dom.Page, error) {
	return s.repo.Page(ctx, tenantID, incidentID)
}
