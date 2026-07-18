package contactus

import (
	"errors"
	"strings"
	"time"
)

// Mail delivery states for a contact-us inquiry. These map directly to the
// request_forms.contact_us.mail_status CHECK constraint.
const (
	// MailStatusPending — the submission is saved but the admin notification
	// has not been attempted yet.
	MailStatusPending = "PENDING"
	// MailStatusSent — the admin notification was delivered successfully.
	MailStatusSent = "SENT"
	// MailStatusNotSent — delivery was attempted and failed. The reason is
	// recorded in MailError.
	MailStatusNotSent = "NOT_SENT"
)

// Domain errors.
var (
	ErrInquiryTypeRequired = errors.New("inquiry type is required")
	ErrInvalidInquiryType  = errors.New("unsupported inquiry type")
	ErrFullNameRequired    = errors.New("full name is required")
	ErrWorkEmailRequired   = errors.New("work email is required")
	ErrWorkEmailInvalid    = errors.New("work email is not a valid address")
	ErrCountryRequired     = errors.New("country / region is required")
	ErrMessageRequired     = errors.New("message is required")
	ErrConsentRequired     = errors.New("consent is required to process this inquiry")
)

// validInquiryTypes maps the slug the contact-us <select> submits to a
// human-readable label used in the admin notification. The frontend posts the
// slug (option value), so the keys match those values verbatim.
var validInquiryTypes = map[string]string{
	"sales":       "Platform Sales",
	"support":     "Customer Support",
	"partnership": "Partnerships",
	"developers":  "Developers & APIs",
	"security":    "Security & Compliance",
	"press":       "Press & Media",
}

// ContactInquiry is the aggregate root for the Contact-Us bounded context.
type ContactInquiry struct {
	ContactUsID   string
	InquiryType   string
	FullName      string
	WorkEmail     string
	Country       string
	Message       string
	Consent       bool
	SourcePage    string
	CorrelationID string

	// Mail delivery tracking.
	MailStatus string
	MailError  string
	MailedAt   *time.Time

	CreatedAt time.Time
	UpdatedAt time.Time
}

// Validate enforces structural invariants before persistence.
func (c *ContactInquiry) Validate() error {
	c.InquiryType = strings.TrimSpace(c.InquiryType)
	c.FullName = strings.TrimSpace(c.FullName)
	c.WorkEmail = strings.TrimSpace(c.WorkEmail)
	c.Country = strings.TrimSpace(c.Country)
	c.Message = strings.TrimSpace(c.Message)

	if c.InquiryType == "" {
		return ErrInquiryTypeRequired
	}
	if _, ok := validInquiryTypes[c.InquiryType]; !ok {
		return ErrInvalidInquiryType
	}
	if c.FullName == "" {
		return ErrFullNameRequired
	}
	if c.WorkEmail == "" {
		return ErrWorkEmailRequired
	}
	if !looksLikeEmail(c.WorkEmail) {
		return ErrWorkEmailInvalid
	}
	if c.Country == "" {
		return ErrCountryRequired
	}
	if c.Message == "" {
		return ErrMessageRequired
	}
	if !c.Consent {
		return ErrConsentRequired
	}

	// Defensive cap on the free-text field.
	if len(c.Message) > 4000 {
		c.Message = c.Message[:4000]
	}
	return nil
}

// InquiryTypeLabel returns the human-readable label for the stored slug,
// falling back to the raw value if it is not a known type.
func (c *ContactInquiry) InquiryTypeLabel() string {
	if label, ok := validInquiryTypes[c.InquiryType]; ok {
		return label
	}
	return c.InquiryType
}

// New initialises a ContactInquiry in the mail-pending state.
func New(id, inquiryType, fullName, workEmail, country, message string, consent bool, sourcePage, correlationID string) (*ContactInquiry, error) {
	now := time.Now().UTC()
	c := &ContactInquiry{
		ContactUsID:   id,
		InquiryType:   inquiryType,
		FullName:      fullName,
		WorkEmail:     workEmail,
		Country:       country,
		Message:       message,
		Consent:       consent,
		SourcePage:    sourcePage,
		CorrelationID: correlationID,
		MailStatus:    MailStatusPending,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// MarkMailSent records a successful admin notification.
func (c *ContactInquiry) MarkMailSent() {
	now := time.Now().UTC()
	c.MailStatus = MailStatusSent
	c.MailError = ""
	c.MailedAt = &now
	c.UpdatedAt = now
}

// MarkMailFailed records that the admin notification could not be delivered,
// and why. The submission itself is never discarded on a mail failure — the
// reason is stored so it can be retried or investigated later.
func (c *ContactInquiry) MarkMailFailed(reason string) {
	c.MailStatus = MailStatusNotSent
	c.MailError = strings.TrimSpace(reason)
	c.MailedAt = nil
	c.UpdatedAt = time.Now().UTC()
}

// looksLikeEmail is a cheap structural sanity check — full RFC 5322 validation
// is deliberately out of scope; the address is confirmed by the reply flow.
func looksLikeEmail(s string) bool {
	at := strings.IndexByte(s, '@')
	if at <= 0 || at == len(s)-1 {
		return false
	}
	dot := strings.LastIndexByte(s, '.')
	return dot > at+1 && dot < len(s)-1
}
