// Package oncall is who is told when an incident opens, and who is told next
// when nobody takes it (closure item 32).
package oncall

import (
	"context"
	"errors"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	SMS   = "SMS"
	Email = "EMAIL"

	StatusSent    = "SENT"
	StatusFailed  = "FAILED"
	StatusUnknown = "UNKNOWN"

	// Levels is how many people can be on duty at once: one per level.
	Levels = 3
	// CodeLife is how long a confirmation code works; CodeEvery is the shortest
	// time between two codes to one person.
	CodeLife     = 10 * time.Minute
	CodeEvery    = time.Minute
	CodeAttempts = 5
	// MaxShift bounds one shift, so a typing mistake cannot put one person on
	// duty for months.
	MaxShift = 14 * 24 * time.Hour
	// USPrefix starts a phone that can get texts: they go through the US carrier.
	USPrefix = "+1"
	// quickSteps is how many steps are ack_minutes apart: each level once, then
	// everyone three times. After that everyone is told once an hour.
	quickSteps = Levels + 3
)

var (
	ErrInvalid    = errors.New("invalid on-call input")
	ErrNotFound   = errors.New("not found")
	ErrConflict   = errors.New("changed by someone else; read it again")
	ErrOverlap    = errors.New("somebody already has this level in that time")
	ErrCode       = errors.New("the code is wrong or too old; ask for a new one")
	ErrTooSoon    = errors.New("a code was sent less than a minute ago")
	ErrChannelOff = errors.New("this deployment cannot send on that channel yet")
	ErrInUse      = errors.New("this person still has shifts or is the recovery contact; change those first")
	ErrNotReady   = errors.New("not ready to switch on")
	// ErrRefused: the carrier said it will not send. Any other error from
	// it leaves unknown whether the text went out.
	ErrRefused     = errors.New("refused by the carrier")
	ErrUnconfirmed = errors.New("this person has not confirmed a phone or email yet")
)

// Invalid is an ErrInvalid with the reason shown to the caller.
type Invalid string

func (e Invalid) Error() string        { return string(e) }
func (e Invalid) Is(target error) bool { return target == ErrInvalid }

type Settings struct {
	TenantID          string     `json:"-"`
	Enabled           bool       `json:"enabled"`
	EnabledAt         *time.Time `json:"enabled_at,omitempty"`
	TeamName          string     `json:"team_name"`
	Severities        []string   `json:"page_severities"`
	AckMinutes        int        `json:"ack_minutes"`
	RecoveryContactID string     `json:"recovery_contact_id,omitempty"`
	Reason            string     `json:"reason"`
	Version           int        `json:"version"`
	UpdatedBy         string     `json:"updated_by,omitempty"`
}

var severities = []string{"P1", "P2", "P3", "P4"}

func (s *Settings) Check() error {
	s.TeamName, s.Reason = strings.TrimSpace(s.TeamName), strings.TrimSpace(s.Reason)
	switch {
	case s.TeamName == "" || len([]rune(s.TeamName)) > 60:
		return Invalid("team_name is needed, 60 characters at most")
	case s.Reason == "" || len([]rune(s.Reason)) > 500:
		return Invalid("a reason is needed, 500 characters at most")
	case s.AckMinutes < 2 || s.AckMinutes > 60:
		return Invalid("ack_minutes must be from 2 to 60")
	case !slices.Contains(s.Severities, "P1"):
		return Invalid("page_severities must include P1")
	}
	for _, v := range s.Severities {
		if !slices.Contains(severities, v) {
			return Invalid("page_severities may hold P1, P2, P3 and P4")
		}
	}
	slices.Sort(s.Severities)
	s.Severities = slices.Compact(s.Severities)
	return nil
}

type Contact struct {
	ContactID        string     `json:"contact_id"`
	Name             string     `json:"name"`
	Phone            string     `json:"phone,omitempty"`
	Email            string     `json:"email,omitempty"`
	PhoneConfirmedAt *time.Time `json:"phone_confirmed_at,omitempty"`
	EmailConfirmedAt *time.Time `json:"email_confirmed_at,omitempty"`
	Version          int        `json:"version"`
}

var e164 = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)

func (c *Contact) Check() error {
	c.Name, c.Email = strings.TrimSpace(c.Name), strings.TrimSpace(c.Email)
	c.Phone = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "").Replace(c.Phone)
	if c.Name == "" || len([]rune(c.Name)) > 100 {
		return Invalid("a name is needed, 100 characters at most")
	}
	if c.Phone == "" && c.Email == "" {
		return Invalid("a phone or an email is needed")
	}
	if c.Phone != "" && !e164.MatchString(c.Phone) {
		return Invalid("the phone must start with + and the country code")
	}
	if c.Phone != "" && !(strings.HasPrefix(c.Phone, USPrefix) && len(c.Phone) == 12) {
		return Invalid("the phone must be a US line of this brand: +1 and ten digits")
	}
	if c.Email != "" {
		a, err := mail.ParseAddress(c.Email)
		if err != nil || a.Address != c.Email || len(c.Email) > 254 {
			return Invalid("the email address is not valid")
		}
	}
	return nil
}

// Address is where the channel reaches this person.
func (c Contact) Address(channel string) string {
	if channel == SMS {
		return c.Phone
	}
	return c.Email
}

// Channels are the confirmed ways to reach this person among those that work.
func (c Contact) Channels(working []string) []string {
	var out []string
	if c.PhoneConfirmedAt != nil && slices.Contains(working, SMS) {
		out = append(out, SMS)
	}
	if c.EmailConfirmedAt != nil && slices.Contains(working, Email) {
		out = append(out, Email)
	}
	return out
}

type Shift struct {
	ShiftID   string    `json:"shift_id"`
	Level     int       `json:"level"`
	ContactID string    `json:"contact_id"`
	StartsAt  time.Time `json:"starts_at"`
	EndsAt    time.Time `json:"ends_at"`
}

func (s Shift) Check(now time.Time) error {
	switch {
	case s.Level < 1 || s.Level > Levels:
		return Invalid("level must be 1, 2 or 3")
	case s.ContactID == "":
		return Invalid("contact_id is needed")
	case !s.EndsAt.After(s.StartsAt):
		return Invalid("a shift must end after it starts")
	case s.EndsAt.Sub(s.StartsAt) > MaxShift:
		return Invalid("a shift can last 14 days at most")
	case !s.EndsAt.After(now):
		return Invalid("a shift cannot be in the past")
	}
	return nil
}

func (s Shift) On(at time.Time) bool { return !at.Before(s.StartsAt) && at.Before(s.EndsAt) }

type Span struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// Gaps are the times between from and to with nobody on duty at level 1.
func Gaps(shifts []Shift, from, to time.Time) []Span {
	var first []Shift
	for _, s := range shifts {
		if s.Level == 1 && s.EndsAt.After(from) && s.StartsAt.Before(to) {
			first = append(first, s)
		}
	}
	slices.SortFunc(first, func(a, b Shift) int { return a.StartsAt.Compare(b.StartsAt) })
	out := []Span{}
	at := from
	for _, s := range first {
		if s.StartsAt.After(at) {
			out = append(out, Span{at, s.StartsAt})
		}
		if s.EndsAt.After(at) {
			at = s.EndsAt
		}
	}
	if at.Before(to) {
		out = append(out, Span{at, to})
	}
	return out
}

// Next says who is told after the given step: the next level that has somebody
// on duty who can be reached, and after the last level everybody who can be.
// No contacts means nobody can be reached at all.
func Next(step int, shifts []Shift, contacts []Contact, working []string, now time.Time) (int, []Contact) {
	for level := step + 1; level <= Levels; level++ {
		for _, s := range shifts {
			if s.Level != level || !s.On(now) {
				continue
			}
			for _, c := range contacts {
				if c.ContactID == s.ContactID && len(c.Channels(working)) > 0 {
					return level, []Contact{c}
				}
			}
		}
	}
	var all []Contact
	for _, c := range contacts {
		if len(c.Channels(working)) > 0 {
			all = append(all, c)
		}
	}
	return max(step, Levels) + 1, all
}

// Wait is how long after a step the next one follows.
func Wait(step, ackMinutes int) time.Duration {
	if step > quickSteps {
		return time.Hour
	}
	return time.Duration(ackMinutes) * time.Minute
}

// Due is a page whose next step is due.
type Due struct {
	PageID, TenantID, IncidentID string
	Step                         int
}

// Outgoing is one message to send.
type Outgoing struct {
	MessageID, TenantID, Channel string
	Step                         int
	Contact                      Contact
	Settings                     Settings
	RecoveryName                 string
	Severity, Title, Description string
	OpenedAt                     time.Time
}

// Message is one message as the incident's page history shows it.
type Message struct {
	Step      int        `json:"step"`
	Name      string     `json:"name"`
	Channel   string     `json:"channel"`
	Status    string     `json:"status"`
	Detail    string     `json:"detail,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	SentAt    *time.Time `json:"sent_at,omitempty"`
}

// Page is the page history of one incident.
type Page struct {
	Status         string     `json:"status"`
	Step           int        `json:"step"`
	NextAt         *time.Time `json:"next_at,omitempty"`
	AcknowledgedBy string     `json:"acknowledged_by,omitempty"`
	AcknowledgedAt *time.Time `json:"acknowledged_at,omitempty"`
	Messages       []Message  `json:"messages"`
}

// Repository stores the rota and the pages.
type Repository interface {
	Settings(ctx context.Context, tenantID string) (Settings, error) // ErrNotFound before the first save
	PutSettings(ctx context.Context, s Settings, actor string) error
	Contacts(ctx context.Context, tenantID string) ([]Contact, error)
	AddContact(ctx context.Context, tenantID string, c Contact, actor string) (string, error)
	ChangeContact(ctx context.Context, tenantID string, c Contact, actor string) error
	RemoveContact(ctx context.Context, tenantID, contactID, actor string) error
	SetCode(ctx context.Context, tenantID, contactID, channel, address, hash string) error
	Confirm(ctx context.Context, tenantID, contactID, channel, hash string) error
	Shifts(ctx context.Context, tenantID string, from, to time.Time) ([]Shift, error)
	AddShifts(ctx context.Context, tenantID string, shifts []Shift, actor string) error
	EndShift(ctx context.Context, tenantID, shiftID, actor string) error
	LastRun(ctx context.Context) (*time.Time, error)
	Page(ctx context.Context, tenantID, incidentID string) (*Page, error)

	// The checker.
	Beat(ctx context.Context) error
	EnabledTenants(ctx context.Context) ([]string, error)
	OpenPages(ctx context.Context) (int64, error)
	Acknowledge(ctx context.Context) error
	HurryFailed(ctx context.Context) error
	DuePages(ctx context.Context, limit int) ([]Due, error)
	// Step moves a page on and stores its messages, unless somebody took the
	// incident or another replica moved the page first (false).
	Step(ctx context.Context, d Due, to int, wait time.Duration, contacts []Contact, working []string) (bool, error)
	Claim(ctx context.Context, limit int) ([]Outgoing, error)
	Finish(ctx context.Context, tenantID, messageID, status, providerRef, detail string) error
	Abandon(ctx context.Context, before time.Time) error
	// TextSenders are the tenant's connectors that can text a line.
	TextSenders(ctx context.Context, tenantID string) ([]TextSender, error)
}

// TextSender is a carrier connector with its admin SMS values, which it shares
// with the customer line alerts.
type TextSender struct{ ConnectorID, BrandID, ServiceGrade, Language string }
