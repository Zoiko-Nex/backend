package demorequest

import (
	"errors"
	"strings"
	"time"
)

// Mail delivery states for a demo request. These map directly to the
// request_forms.demo_requests.mail_status CHECK constraint.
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
	ErrFullNameRequired     = errors.New("full name is required")
	ErrWorkEmailRequired    = errors.New("work email is required")
	ErrWorkEmailInvalid     = errors.New("work email is not a valid address")
	ErrOrganizationRequired = errors.New("organization is required")
	ErrCountryRequired      = errors.New("country / primary market is required")
	ErrOperatorTypeRequired = errors.New("operator type is required")
	ErrInvalidOperatorType  = errors.New("unsupported operator type")
)

// validOperatorTypes mirrors the <select> options on the request-a-demo form.
var validOperatorTypes = map[string]bool{
	"tier-1-mno": true, "tier-2-mno": true, "mvne": true, "mvna": true,
	"mvno": true, "enterprise-iot": true, "strategic-partner": true, "other": true,
}

// DemoRequest is the aggregate root for the Request-a-Demo bounded context.
type DemoRequest struct {
	DemoRequestID       string
	FullName            string
	WorkEmail           string
	Organization        string
	JobTitle            string
	Country             string
	OperatorType        string
	ProjectRequirements string
	SourcePage          string
	CorrelationID       string

	// Mail delivery tracking.
	MailStatus string
	MailError  string
	MailedAt   *time.Time

	CreatedAt time.Time
	UpdatedAt time.Time
}

// Validate enforces structural invariants before persistence.
func (d *DemoRequest) Validate() error {
	d.FullName = strings.TrimSpace(d.FullName)
	d.WorkEmail = strings.TrimSpace(d.WorkEmail)
	d.Organization = strings.TrimSpace(d.Organization)
	d.Country = strings.TrimSpace(d.Country)
	d.OperatorType = strings.TrimSpace(d.OperatorType)

	if d.FullName == "" {
		return ErrFullNameRequired
	}
	if d.WorkEmail == "" {
		return ErrWorkEmailRequired
	}
	if !looksLikeEmail(d.WorkEmail) {
		return ErrWorkEmailInvalid
	}
	if d.Organization == "" {
		return ErrOrganizationRequired
	}
	if d.Country == "" {
		return ErrCountryRequired
	}
	if d.OperatorType == "" {
		return ErrOperatorTypeRequired
	}
	if !validOperatorTypes[d.OperatorType] {
		return ErrInvalidOperatorType
	}

	// Match the form's 1500-char cap on the optional free-text field.
	if len(d.ProjectRequirements) > 1500 {
		d.ProjectRequirements = d.ProjectRequirements[:1500]
	}
	return nil
}

// New initialises a DemoRequest in the mail-pending state.
func New(id, fullName, workEmail, organization, jobTitle, country, operatorType, projectRequirements, sourcePage, correlationID string) (*DemoRequest, error) {
	now := time.Now().UTC()
	d := &DemoRequest{
		DemoRequestID:       id,
		FullName:            fullName,
		WorkEmail:           workEmail,
		Organization:        organization,
		JobTitle:            strings.TrimSpace(jobTitle),
		Country:             country,
		OperatorType:        operatorType,
		ProjectRequirements: strings.TrimSpace(projectRequirements),
		SourcePage:          sourcePage,
		CorrelationID:       correlationID,
		MailStatus:          MailStatusPending,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	if err := d.Validate(); err != nil {
		return nil, err
	}
	return d, nil
}

// MarkMailSent records a successful admin notification.
func (d *DemoRequest) MarkMailSent() {
	now := time.Now().UTC()
	d.MailStatus = MailStatusSent
	d.MailError = ""
	d.MailedAt = &now
	d.UpdatedAt = now
}

// MarkMailFailed records that the admin notification could not be delivered,
// and why. The submission itself is never discarded on a mail failure — the
// reason is stored so it can be retried or investigated later.
func (d *DemoRequest) MarkMailFailed(reason string) {
	d.MailStatus = MailStatusNotSent
	d.MailError = strings.TrimSpace(reason)
	d.MailedAt = nil
	d.UpdatedAt = time.Now().UTC()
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
