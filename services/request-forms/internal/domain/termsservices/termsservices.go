package termsservices

import (
	"errors"
	"strings"
	"time"
)

// Mail delivery states for a terms-and-services review request. These map
// directly to the request_forms.terms_services.mail_status CHECK constraint.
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
	ErrCompanyRequired     = errors.New("company name is required")
	ErrRoleRequired        = errors.New("role is required")
	ErrEmailRequired       = errors.New("work email is required")
	ErrEmailInvalid        = errors.New("work email is not a valid address")
	ErrCompanyTypeRequired = errors.New("company type is required")
	ErrInvalidCompanyType  = errors.New("unsupported company type")
	ErrReviewNeedRequired  = errors.New("review need is required")
	ErrInvalidReviewNeed   = errors.New("unsupported review need")
	ErrInvalidTimeline     = errors.New("unsupported timeline")
	ErrConsentRequired     = errors.New("consent is required to process this request")
)

// validCompanyTypes maps the slug the <select> submits to a human-readable
// label used in the admin notification. Keys match the option values verbatim.
var validCompanyTypes = map[string]string{
	"operator":   "Operator",
	"mvno":       "MVNO / MVNE",
	"enterprise": "Enterprise",
}

// validReviewNeeds maps the review-scope slug to its display label.
var validReviewNeeds = map[string]string{
	"full":     "Full Legal Review",
	"dpa":      "DPA Only",
	"security": "Security Compliance",
}

// validTimelines maps the optional timeline slug to its display label. Empty is
// allowed (the field is optional).
var validTimelines = map[string]string{
	"q1": "This Quarter",
	"q2": "Next Quarter",
	"h2": "Later this year",
}

// TermsRequest is the aggregate root for the Terms-and-Services bounded context.
// It represents a request for legal / terms review submitted from the public
// marketing site.
type TermsRequest struct {
	TermsServiceID string
	Company        string
	Role           string
	Email          string
	CompanyType    string
	LaunchMarket   string
	ReviewNeed     string
	Timeline       string
	Message        string
	Consent        bool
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
func (t *TermsRequest) Validate() error {
	t.Company = strings.TrimSpace(t.Company)
	t.Role = strings.TrimSpace(t.Role)
	t.Email = strings.TrimSpace(t.Email)
	t.CompanyType = strings.TrimSpace(t.CompanyType)
	t.LaunchMarket = strings.TrimSpace(t.LaunchMarket)
	t.ReviewNeed = strings.TrimSpace(t.ReviewNeed)
	t.Timeline = strings.TrimSpace(t.Timeline)
	t.Message = strings.TrimSpace(t.Message)

	if t.Company == "" {
		return ErrCompanyRequired
	}
	if t.Role == "" {
		return ErrRoleRequired
	}
	if t.Email == "" {
		return ErrEmailRequired
	}
	if !looksLikeEmail(t.Email) {
		return ErrEmailInvalid
	}
	if t.CompanyType == "" {
		return ErrCompanyTypeRequired
	}
	if _, ok := validCompanyTypes[t.CompanyType]; !ok {
		return ErrInvalidCompanyType
	}
	if t.ReviewNeed == "" {
		return ErrReviewNeedRequired
	}
	if _, ok := validReviewNeeds[t.ReviewNeed]; !ok {
		return ErrInvalidReviewNeed
	}
	// Timeline is optional; validate only when present.
	if t.Timeline != "" {
		if _, ok := validTimelines[t.Timeline]; !ok {
			return ErrInvalidTimeline
		}
	}
	// The public form guarantees consent client-side before it POSTs; the
	// handler defaults an omitted consent to true. A false value here means
	// the caller explicitly refused, which we reject.
	if !t.Consent {
		return ErrConsentRequired
	}

	// Defensive cap on the free-text field.
	if len(t.Message) > 4000 {
		t.Message = t.Message[:4000]
	}
	return nil
}

// CompanyTypeLabel returns the human-readable label for the stored slug,
// falling back to the raw value if it is not a known type.
func (t *TermsRequest) CompanyTypeLabel() string {
	if label, ok := validCompanyTypes[t.CompanyType]; ok {
		return label
	}
	return t.CompanyType
}

// ReviewNeedLabel returns the human-readable label for the review-need slug.
func (t *TermsRequest) ReviewNeedLabel() string {
	if label, ok := validReviewNeeds[t.ReviewNeed]; ok {
		return label
	}
	return t.ReviewNeed
}

// TimelineLabel returns the human-readable label for the timeline slug, or an
// empty string when no timeline was provided.
func (t *TermsRequest) TimelineLabel() string {
	if t.Timeline == "" {
		return ""
	}
	if label, ok := validTimelines[t.Timeline]; ok {
		return label
	}
	return t.Timeline
}

// New initialises a TermsRequest in the mail-pending state.
func New(id, company, role, email, companyType, launchMarket, reviewNeed, timeline, message string, consent bool, sourcePage, correlationID string) (*TermsRequest, error) {
	now := time.Now().UTC()
	t := &TermsRequest{
		TermsServiceID: id,
		Company:        company,
		Role:           role,
		Email:          email,
		CompanyType:    companyType,
		LaunchMarket:   launchMarket,
		ReviewNeed:     reviewNeed,
		Timeline:       timeline,
		Message:        message,
		Consent:        consent,
		SourcePage:     sourcePage,
		CorrelationID:  correlationID,
		MailStatus:     MailStatusPending,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := t.Validate(); err != nil {
		return nil, err
	}
	return t, nil
}

// MarkMailSent records a successful admin notification.
func (t *TermsRequest) MarkMailSent() {
	now := time.Now().UTC()
	t.MailStatus = MailStatusSent
	t.MailError = ""
	t.MailedAt = &now
	t.UpdatedAt = now
}

// MarkMailFailed records that the admin notification could not be delivered,
// and why. The submission itself is never discarded on a mail failure — the
// reason is stored so it can be retried or investigated later.
func (t *TermsRequest) MarkMailFailed(reason string) {
	t.MailStatus = MailStatusNotSent
	t.MailError = strings.TrimSpace(reason)
	t.MailedAt = nil
	t.UpdatedAt = time.Now().UTC()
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
