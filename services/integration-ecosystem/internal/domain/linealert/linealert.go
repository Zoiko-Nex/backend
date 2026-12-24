// Package linealert holds the customer alerts sent when someone asks to move a
// US line away from its owner: a port-out validation or a SIM change (D08,
// backend #196; 47 CFR 64.2010(h) and 52.37).
//
// An alert is queued when the request is received, before the carrier acts,
// including a request that is refused or held. It is sent to the line itself
// through the carrier's admin SMS, which reaches a suspended line too. It is
// sent at most once: a duplicate is visible to the customer and the carrier
// does not deduplicate, so an alert whose outcome is not known is never
// resent; it opens an incident for a person instead.
//
// The full number and ICCID are kept only while the alert waits to be sent.
// Once it is finished they are cleared and only the last four digits remain.
package linealert

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// Request types: what the customer is alerted about.
const (
	TypePortOut   = "PORT_OUT"
	TypeSIMChange = "SIM_CHANGE"
)

// Alert statuses. PENDING waits for the sender. SENDING is claimed by it; an
// alert left in SENDING (the process died mid-call) is not resent, it is
// finished as UNKNOWN. SENT, FAILED and UNKNOWN are final.
const (
	StatusPending = "PENDING"
	StatusSending = "SENDING"
	StatusSent    = "SENT"
	StatusFailed  = "FAILED"
	StatusUnknown = "UNKNOWN"
	// StatusWithheld: the line has a Safe Connections hold, so nothing was
	// sent (no SMS, no email) and no incident was raised.
	StatusWithheld = "WITHHELD"
)

// DispatchTarget is the internal target for the first dispatch of an alert
// (#196: within 60 s, with an incident when missed).
const DispatchTarget = 60 * time.Second

// LastFourPlaceholder is replaced by the last four digits of the line in a
// message template. It is the only placeholder.
const LastFourPlaceholder = "{last4}"

// MaxMessageRunes caps a template. The carrier's limit is not documented yet
// (MVNO-C question 4.3); this keeps a message to a few SMS segments.
const MaxMessageRunes = 320

var (
	ErrNotFound         = errors.New("line alert not found")
	ErrInvalidType      = errors.New("request type must be PORT_OUT or SIM_CHANGE")
	ErrNoLine           = errors.New("a line alert needs the line's number and ICCID")
	ErrNoSettings       = errors.New("this connector has no line alert settings: the alert cannot be sent")
	ErrInvalidSettings  = errors.New("invalid line alert settings")
	ErrSettingsConflict = errors.New("line alert settings were changed by someone else; reload and retry")
)

// Alert is one customer alert.
type Alert struct {
	AlertID     string
	TenantID    string
	BrandID     string
	ConnectorID string
	RequestType string
	// SourceRef identifies the request alerted about (the callback id of a
	// port-out validation, the idempotency key of a SIM change). One alert per
	// request: queueing the same request again is a no-op.
	SourceRef string
	// Decision is what ZoikoNex answered or will do: e.g. 6P, 7A, ALLOWED,
	// REFUSED. Kept for the record; the message does not depend on it.
	Decision string
	// MSISDN and ICCID are present only while the alert is PENDING or SENDING.
	MSISDN        string
	ICCID         string
	MSISDNLast4   string
	Status        string
	InvocationID  string
	Detail        string
	CorrelationID string
	CreatedAt     time.Time
	SentAt        *time.Time
	// OverdueRaised marks that the 60 s incident was already opened.
	OverdueRaised bool
	// Email fallback (D08 A3.3), tried once when the SMS was not delivered.
	FallbackStatus string
	FallbackDetail string
	FallbackAt     *time.Time
}

// Email fallback statuses. SENDING is claimed; an email left SENDING is never
// resent. SENT and FAILED are what the mail server answered; NOT_AVAILABLE
// means no email could be tried (no text set, no mail server, no verified
// address), with the reason in the detail.
const (
	FallbackSending      = "SENDING"
	FallbackSent         = "SENT"
	FallbackFailed       = "FAILED"
	FallbackNotAvailable = "NOT_AVAILABLE"
)

// Email template limits.
const (
	MaxEmailSubjectRunes = 200
	MaxEmailBodyRunes    = 2000
)

// ErrNoEmailSettings: the connector has no email fallback text.
var ErrNoEmailSettings = errors.New("this connector has no email fallback text")

// EmailSettings are a connector's email fallback text, written by the brand.
// They are separate from Settings so the email can be set up before the
// carrier values the SMS needs are known.
type EmailSettings struct {
	ConnectorID      string    `json:"connector_id"`
	TenantID         string    `json:"-"`
	PortOutSubject   string    `json:"port_out_subject"`
	PortOutBody      string    `json:"port_out_body"`
	SIMChangeSubject string    `json:"sim_change_subject"`
	SIMChangeBody    string    `json:"sim_change_body"`
	Version          int       `json:"version"`
	UpdatedBy        string    `json:"updated_by,omitempty"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// Validate checks the email text: a body must name the line by its last four
// digits; a subject is one line; {last4} is the only placeholder.
func (s *EmailSettings) Validate() error {
	fields := []struct {
		name string
		v    *string
		max  int
		body bool
	}{
		{"port_out_subject", &s.PortOutSubject, MaxEmailSubjectRunes, false},
		{"port_out_body", &s.PortOutBody, MaxEmailBodyRunes, true},
		{"sim_change_subject", &s.SIMChangeSubject, MaxEmailSubjectRunes, false},
		{"sim_change_body", &s.SIMChangeBody, MaxEmailBodyRunes, true},
	}
	for _, f := range fields {
		*f.v = strings.TrimSpace(*f.v)
		bad := func(why string) error { return errors.Join(ErrInvalidSettings, errors.New(f.name+" "+why)) }
		switch {
		case *f.v == "":
			return bad("is required")
		case utf8.RuneCountInString(*f.v) > f.max:
			return bad("is too long")
		case !f.body && strings.ContainsAny(*f.v, "\r\n"):
			return bad("must be one line")
		case f.body && !strings.Contains(*f.v, LastFourPlaceholder):
			return bad("must contain {last4} so the customer knows which line it is")
		case strings.ContainsAny(strings.ReplaceAll(*f.v, LastFourPlaceholder, ""), "{}"):
			return bad("may contain no placeholder other than {last4}")
		}
	}
	return nil
}

// Email renders the subject and plain-text body for one alert.
func (s *EmailSettings) Email(requestType, last4 string) (subject, body string, err error) {
	switch requestType {
	case TypePortOut:
		subject, body = s.PortOutSubject, s.PortOutBody
	case TypeSIMChange:
		subject, body = s.SIMChangeSubject, s.SIMChangeBody
	default:
		return "", "", ErrInvalidType
	}
	if subject == "" || body == "" || last4 == "" {
		return "", "", ErrNoEmailSettings
	}
	return strings.ReplaceAll(subject, LastFourPlaceholder, last4), strings.ReplaceAll(body, LastFourPlaceholder, last4), nil
}

// MaskEmail keeps the first letter and the domain: o***@example.com.
func MaskEmail(email string) string {
	at := strings.LastIndex(email, "@")
	if at < 1 {
		return "***"
	}
	return email[:1] + "***" + email[at:]
}

// Settings are a connector's alert settings: the carrier values the SMS needs
// and the customer-facing text, both supplied by people (MVNO-C, the brand),
// never defaulted in code.
type Settings struct {
	ConnectorID      string `json:"connector_id"`
	TenantID         string `json:"-"`
	ServiceGrade     string `json:"service_grade"`
	Language         string `json:"language"`
	PortOutMessage   string `json:"port_out_message"`
	SIMChangeMessage string `json:"sim_change_message"`
	Version          int    `json:"version"`
	UpdatedBy        string `json:"updated_by,omitempty"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// Validate checks the settings. Every template must name the line by its last
// four digits and nothing else, so the customer knows which line it is and a
// template cannot ask for data the sender does not have.
func (s *Settings) Validate() error {
	s.ServiceGrade = strings.TrimSpace(s.ServiceGrade)
	s.Language = strings.TrimSpace(s.Language)
	s.PortOutMessage = strings.TrimSpace(s.PortOutMessage)
	s.SIMChangeMessage = strings.TrimSpace(s.SIMChangeMessage)
	if s.ServiceGrade == "" || len(s.ServiceGrade) > 50 {
		return errors.Join(ErrInvalidSettings, errors.New("service_grade is required (the admin SMS code MVNO-C configured for the account)"))
	}
	if s.Language == "" || len(s.Language) > 10 {
		return errors.Join(ErrInvalidSettings, errors.New("language is required (the carrier's language code)"))
	}
	for name, msg := range map[string]string{"port_out_message": s.PortOutMessage, "sim_change_message": s.SIMChangeMessage} {
		if err := validateTemplate(msg); err != nil {
			return errors.Join(ErrInvalidSettings, errors.New(name+": "+err.Error()))
		}
	}
	return nil
}

func validateTemplate(msg string) error {
	if msg == "" {
		return errors.New("is required")
	}
	if utf8.RuneCountInString(msg) > MaxMessageRunes {
		return errors.New("is longer than 320 characters")
	}
	if !strings.Contains(msg, LastFourPlaceholder) {
		return errors.New("must contain {last4} so the customer knows which line it is")
	}
	if strings.ContainsAny(strings.ReplaceAll(msg, LastFourPlaceholder, ""), "{}") {
		return errors.New("may contain no placeholder other than {last4}")
	}
	return nil
}

// Message renders the text for one alert.
func (s *Settings) Message(requestType, last4 string) (string, error) {
	var tmpl string
	switch requestType {
	case TypePortOut:
		tmpl = s.PortOutMessage
	case TypeSIMChange:
		tmpl = s.SIMChangeMessage
	default:
		return "", ErrInvalidType
	}
	if tmpl == "" || last4 == "" {
		return "", ErrNoSettings
	}
	return strings.ReplaceAll(tmpl, LastFourPlaceholder, last4), nil
}

// ValidType reports whether t is a request type.
func ValidType(t string) bool { return t == TypePortOut || t == TypeSIMChange }

// Last4 is the last four digits of a number, or "" when it has fewer.
func Last4(number string) string {
	var digits []rune
	for _, r := range number {
		if r >= '0' && r <= '9' {
			digits = append(digits, r)
		}
	}
	if len(digits) < 4 {
		return ""
	}
	return string(digits[len(digits)-4:])
}

// Repository stores alerts and settings.
type Repository interface {
	// Enqueue stores a PENDING alert. It reports false when an alert for the
	// same connector, request type and source already exists.
	Enqueue(ctx context.Context, a *Alert) (bool, error)
	// Claim moves up to limit PENDING alerts to SENDING and returns them.
	Claim(ctx context.Context, limit int) ([]Alert, error)
	// Finish records the final status and clears the full number and ICCID.
	Finish(ctx context.Context, alertID, status, invocationID, detail string, at time.Time) error
	// Abandoned finishes as UNKNOWN every alert left SENDING since before t and
	// returns them.
	Abandoned(ctx context.Context, before time.Time) ([]Alert, error)
	// Overdue returns alerts still PENDING since before t whose overdue
	// incident has not been raised, and marks them raised.
	Overdue(ctx context.Context, before time.Time) ([]Alert, error)
	// List returns a tenant's alerts, newest first.
	List(ctx context.Context, tenantID, connectorID string, limit int) ([]Alert, error)

	// ClaimFallback marks an alert's email fallback SENDING, once. It reports
	// false when a fallback was already claimed.
	ClaimFallback(ctx context.Context, alertID string, at time.Time) (bool, error)
	// FinishFallback records the email fallback result.
	FinishFallback(ctx context.Context, alertID, status, detail string, at time.Time) error
	GetEmailSettings(ctx context.Context, connectorID string) (*EmailSettings, error)
	// PutEmailSettings creates (Version 0) or replaces (Version = current).
	PutEmailSettings(ctx context.Context, s *EmailSettings) error

	GetSettings(ctx context.Context, connectorID string) (*Settings, error)
	// PutSettings creates (Version 0) or replaces (Version = current) settings.
	PutSettings(ctx context.Context, s *Settings) error
}
