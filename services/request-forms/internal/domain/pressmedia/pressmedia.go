package pressmedia

import (
	"errors"
	"strings"
	"time"
)

// Mail delivery states for a press / media inquiry. These map directly to the
// request_forms.press_media_inquiries.mail_status CHECK constraint.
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
	ErrFullNameRequired    = errors.New("full name is required")
	ErrDeadlineRequired    = errors.New("deadline is required")
	ErrDetailsRequired     = errors.New("inquiry details are required")
	ErrInquiryTypeRequired = errors.New("inquiry type is required")
	ErrInvalidInquiryType  = errors.New("unsupported inquiry type")
)

// validInquiryTypes mirrors the <select> options on the media-inquiry form.
// The frontend submits the display labels verbatim, so the set matches them.
var validInquiryTypes = map[string]bool{
	"Interview Request": true,
	"Press Release":     true,
	"Data / Statistics": true,
	"Executive Quote":   true,
	"Product Briefing":  true,
}

// PressInquiry is the aggregate root for the Press / Media bounded context.
type PressInquiry struct {
	PressInquiryID string
	FullName       string
	Organization   string
	InquiryType    string
	Deadline       time.Time
	Details        string
	SourcePage     string
	CorrelationID  string

	// Mail delivery tracking.
	MailStatus string
	MailError  string
	MailedAt   *time.Time

	CreatedAt time.Time
	UpdatedAt time.Time
}

// Validate enforces structural invariants before persistence.
func (p *PressInquiry) Validate() error {
	p.FullName = strings.TrimSpace(p.FullName)
	p.Organization = strings.TrimSpace(p.Organization)
	p.InquiryType = strings.TrimSpace(p.InquiryType)
	p.Details = strings.TrimSpace(p.Details)

	if p.FullName == "" {
		return ErrFullNameRequired
	}
	if p.InquiryType == "" {
		return ErrInquiryTypeRequired
	}
	if !validInquiryTypes[p.InquiryType] {
		return ErrInvalidInquiryType
	}
	if p.Deadline.IsZero() {
		return ErrDeadlineRequired
	}
	if p.Details == "" {
		return ErrDetailsRequired
	}

	// Match the form's free-text expectations with a defensive cap.
	if len(p.Details) > 4000 {
		p.Details = p.Details[:4000]
	}
	return nil
}

// New initialises a PressInquiry in the mail-pending state.
func New(id, fullName, organization, inquiryType string, deadline time.Time, details, sourcePage, correlationID string) (*PressInquiry, error) {
	now := time.Now().UTC()
	p := &PressInquiry{
		PressInquiryID: id,
		FullName:       fullName,
		Organization:   organization,
		InquiryType:    inquiryType,
		Deadline:       deadline.UTC(),
		Details:        details,
		SourcePage:     sourcePage,
		CorrelationID:  correlationID,
		MailStatus:     MailStatusPending,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return p, nil
}

// MarkMailSent records a successful admin notification.
func (p *PressInquiry) MarkMailSent() {
	now := time.Now().UTC()
	p.MailStatus = MailStatusSent
	p.MailError = ""
	p.MailedAt = &now
	p.UpdatedAt = now
}

// MarkMailFailed records that the admin notification could not be delivered,
// and why. The submission itself is never discarded on a mail failure — the
// reason is stored so it can be retried or investigated later.
func (p *PressInquiry) MarkMailFailed(reason string) {
	p.MailStatus = MailStatusNotSent
	p.MailError = strings.TrimSpace(reason)
	p.MailedAt = nil
	p.UpdatedAt = time.Now().UTC()
}
