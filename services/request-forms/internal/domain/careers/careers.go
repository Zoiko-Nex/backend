package careers

import (
	"errors"
	"path/filepath"
	"strings"
	"time"
)

// Mail delivery states for a career application. These map directly to the
// request_forms.career_applications.mail_status CHECK constraint.
const (
	MailStatusPending = "PENDING"
	MailStatusSent    = "SENT"
	MailStatusNotSent = "NOT_SENT"
)

// MaxResumeBytes caps the stored résumé at 10 MiB (matches the form copy).
const MaxResumeBytes = 10 << 20

// Domain errors.
var (
	ErrFullNameRequired  = errors.New("full name is required")
	ErrEmailRequired     = errors.New("email is required")
	ErrEmailInvalid      = errors.New("email is not a valid address")
	ErrResumeRequired    = errors.New("résumé file is required")
	ErrResumeEmpty       = errors.New("résumé file is empty")
	ErrResumeTooLarge    = errors.New("résumé exceeds the 10MB limit")
	ErrResumeUnsupported = errors.New("résumé must be a PDF, DOC, or DOCX file")
	ErrConsentRequired   = errors.New("consent is required to process this application")
)

// allowedResumeExts is the authoritative allow-list; the browser-supplied
// content type is unreliable (empty for some .doc files, octet-stream, etc.),
// so the extension is what we validate against.
var allowedResumeExts = map[string]string{
	".pdf":  "application/pdf",
	".doc":  "application/msword",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
}

// CareerApplication is the aggregate root for the Careers bounded context.
type CareerApplication struct {
	CareerApplicationID string
	FullName            string
	Email               string
	Phone               string
	LinkedInURL         string
	PortfolioURL        string
	Experience          string
	Motivation          string

	// Role is the position applied for, captured from the apply-page URL
	// (?role=...). Optional — blank when the form is opened without a role.
	Role string

	// Résumé is stored inline in Postgres (BYTEA). ResumeData is only populated
	// on write; reads for list/detail views deliberately omit the bytes.
	ResumeFilename    string
	ResumeContentType string
	ResumeSize        int64
	ResumeData        []byte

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

// NewInput carries the raw inputs for a new career application.
type NewInput struct {
	CareerApplicationID string
	FullName            string
	Email               string
	Phone               string
	LinkedInURL         string
	PortfolioURL        string
	Experience          string
	Motivation          string
	Role                string
	ResumeFilename      string
	ResumeContentType   string
	ResumeData          []byte
	Consent             bool
	SourcePage          string
	CorrelationID       string
}

// New initialises a CareerApplication in the mail-pending state.
func New(in NewInput) (*CareerApplication, error) {
	now := time.Now().UTC()
	c := &CareerApplication{
		CareerApplicationID: in.CareerApplicationID,
		FullName:            in.FullName,
		Email:               in.Email,
		Phone:               in.Phone,
		LinkedInURL:         in.LinkedInURL,
		PortfolioURL:        in.PortfolioURL,
		Experience:          in.Experience,
		Motivation:          in.Motivation,
		Role:                in.Role,
		ResumeFilename:      in.ResumeFilename,
		ResumeContentType:   in.ResumeContentType,
		ResumeData:          in.ResumeData,
		Consent:             in.Consent,
		SourcePage:          in.SourcePage,
		CorrelationID:       in.CorrelationID,
		MailStatus:          MailStatusPending,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// Validate enforces structural invariants before persistence.
func (c *CareerApplication) Validate() error {
	c.FullName = strings.TrimSpace(c.FullName)
	c.Email = strings.TrimSpace(c.Email)
	c.Phone = strings.TrimSpace(c.Phone)
	c.LinkedInURL = strings.TrimSpace(c.LinkedInURL)
	c.PortfolioURL = strings.TrimSpace(c.PortfolioURL)
	c.Experience = strings.TrimSpace(c.Experience)
	c.Motivation = strings.TrimSpace(c.Motivation)
	c.Role = strings.TrimSpace(c.Role)
	c.ResumeFilename = strings.TrimSpace(c.ResumeFilename)

	if c.FullName == "" {
		return ErrFullNameRequired
	}
	if c.Email == "" {
		return ErrEmailRequired
	}
	if !looksLikeEmail(c.Email) {
		return ErrEmailInvalid
	}
	if c.ResumeFilename == "" {
		return ErrResumeRequired
	}

	ext := strings.ToLower(filepath.Ext(c.ResumeFilename))
	normalizedType, ok := allowedResumeExts[ext]
	if !ok {
		return ErrResumeUnsupported
	}
	// Trust the extension over the browser-supplied MIME type.
	if c.ResumeContentType == "" {
		c.ResumeContentType = normalizedType
	}

	if len(c.ResumeData) == 0 {
		return ErrResumeEmpty
	}
	if len(c.ResumeData) > MaxResumeBytes {
		return ErrResumeTooLarge
	}
	c.ResumeSize = int64(len(c.ResumeData))

	if !c.Consent {
		return ErrConsentRequired
	}

	// Defensive caps on the free-text / URL fields.
	c.LinkedInURL = truncate(c.LinkedInURL, 500)
	c.PortfolioURL = truncate(c.PortfolioURL, 500)
	c.Phone = truncate(c.Phone, 50)
	c.Experience = truncate(c.Experience, 5000)
	c.Motivation = truncate(c.Motivation, 5000)
	c.Role = truncate(c.Role, 255)
	return nil
}

// MarkMailSent records a successful admin notification.
func (c *CareerApplication) MarkMailSent() {
	now := time.Now().UTC()
	c.MailStatus = MailStatusSent
	c.MailError = ""
	c.MailedAt = &now
	c.UpdatedAt = now
}

// MarkMailFailed records that the admin notification could not be delivered,
// and why. The application (résumé included) is never discarded on a mail
// failure — the reason is stored so it can be retried or investigated later.
func (c *CareerApplication) MarkMailFailed(reason string) {
	c.MailStatus = MailStatusNotSent
	c.MailError = strings.TrimSpace(reason)
	c.MailedAt = nil
	c.UpdatedAt = time.Now().UTC()
}

func truncate(s string, max int) string {
	if len(s) > max {
		return s[:max]
	}
	return s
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
