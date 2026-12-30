// Package fraudreport is the free public form to report fraud on a line or an
// account (closure item 37). A report opens a fraud case.
package fraudreport

import (
	"context"
	"errors"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"

	"zoikonex/fraud-risk/internal/domain/fraudcase"
)

var (
	ErrFormNotFound   = errors.New("this report form does not exist or is not open")
	ErrReportNotFound = errors.New("this case did not come from the public form")
	ErrUnavailable    = errors.New("reports cannot be taken online right now")
	ErrTooMany        = errors.New("too many reports were sent; try again in an hour")
	ErrNoDocuments    = errors.New("the documents were not asked for, or were already given")
	ErrDuplicate      = errors.New("this report was already sent")
)

// Invalid is a value the caller must correct.
type Invalid string

func (e Invalid) Error() string { return string(e) }

// What a report can be about, and the case each opens. The score sets only the
// order of work: a line or account in somebody else's hands comes first.
var kinds = map[string]struct {
	caseType string
	score    int
	summary  string
}{
	"SIM_CHANGE":     {fraudcase.CaseTypeSIMSwapFraud, 90, "the number was moved to another SIM"},
	"PORT_OUT":       {fraudcase.CaseTypeAccountTakeover, 90, "the number was moved to another company"},
	"ACCOUNT_ACCESS": {fraudcase.CaseTypeAccountTakeover, 90, "somebody got into the account"},
	"PAYMENT":        {fraudcase.CaseTypePaymentFraud, 70, "a payment the customer did not make"},
	"IDENTITY":       {fraudcase.CaseTypeIdentityFraud, 70, "an account opened in the person's name"},
}

type Form struct {
	FormID    string    `json:"form_id"`
	TenantID  string    `json:"-"`
	BrandID   string    `json:"brand_id"`
	BrandName string    `json:"brand_name"`
	HelpPhone string    `json:"help_phone"`
	HelpEmail string    `json:"help_email"`
	Enabled   bool      `json:"enabled"`
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by"`
}

func (f *Form) Check() error {
	f.BrandName, f.HelpPhone, f.HelpEmail = strings.TrimSpace(f.BrandName), strings.TrimSpace(f.HelpPhone), strings.TrimSpace(f.HelpEmail)
	if _, err := uuid.Parse(f.BrandID); err != nil {
		return Invalid("brand_id must be a UUID")
	}
	if f.BrandName == "" || len(f.BrandName) > 200 {
		return Invalid("brand_name is required")
	}
	if f.HelpPhone != "" && Phone(f.HelpPhone) == "" {
		return Invalid("help_phone is not a phone number")
	}
	if f.HelpEmail != "" && !isEmail(f.HelpEmail) {
		return Invalid("help_email is not an email address")
	}
	if f.Enabled && f.HelpPhone == "" && f.HelpEmail == "" {
		return Invalid("give a phone or an email for people who cannot use the form")
	}
	return nil
}

// Submission is what a person sends. Only Details goes into the case.
type Submission struct {
	SubmissionID    string `json:"submission_id"`
	Kind            string `json:"kind"`
	Name            string `json:"name"`
	Phone           string `json:"phone"`
	Email           string `json:"email"`
	Line            string `json:"line"`
	HappenedOn      string `json:"happened_on"`
	Details         string `json:"details"`
	DocumentsWanted bool   `json:"documents_wanted"`
}

func (s *Submission) Check(now time.Time) error {
	for _, v := range []*string{&s.Name, &s.Phone, &s.Email, &s.Line, &s.HappenedOn, &s.Details} {
		*v = strings.TrimSpace(*v)
	}
	if _, err := uuid.Parse(s.SubmissionID); err != nil {
		return Invalid("submission_id must be a UUID")
	}
	if _, ok := kinds[s.Kind]; !ok {
		return Invalid("choose what happened")
	}
	if s.Name == "" || len(s.Name) > 200 {
		return Invalid("your name is required")
	}
	if s.Phone == "" && s.Email == "" {
		return Invalid("give a phone or an email where we can reach you")
	}
	if s.Phone != "" {
		if s.Phone = Phone(s.Phone); s.Phone == "" {
			return Invalid("the phone we can reach you on is not a phone number")
		}
	}
	if s.Email != "" && !isEmail(s.Email) {
		return Invalid("the email is not an email address")
	}
	if s.Line != "" {
		if s.Line = Phone(s.Line); s.Line == "" {
			return Invalid("the number this is about is not a phone number")
		}
	}
	if s.Line == "" && (s.Kind == "SIM_CHANGE" || s.Kind == "PORT_OUT") {
		return Invalid("the number this is about is required")
	}
	if s.HappenedOn != "" {
		// A day ahead is allowed: the reporter's date can be ahead of ours.
		if d, err := time.Parse(time.DateOnly, s.HappenedOn); err != nil || d.After(now.AddDate(0, 0, 1)) {
			return Invalid("the date must be a past day")
		}
	}
	if s.Details == "" || len(s.Details) > 4000 {
		return Invalid("tell us what happened, in at most 4000 characters")
	}
	return nil
}

// Case is the kind of case the report opens.
func (s *Submission) Case() (caseType, description string, score int) {
	k := kinds[s.Kind]
	return k.caseType, "Public report: " + k.summary + ". " + s.Details, k.score
}

// Phone returns + and digits, taking ten digits as a US number, or "".
func Phone(v string) string {
	var b strings.Builder
	for i, r := range v {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' && i == 0, strings.ContainsRune(" -().", r):
		default:
			return ""
		}
	}
	d := b.String()
	if !strings.HasPrefix(v, "+") && len(d) == 10 {
		d = "1" + d
	}
	if len(d) < 8 || len(d) > 15 {
		return ""
	}
	return "+" + d
}

func isEmail(v string) bool {
	a, err := mail.ParseAddress(v)
	return err == nil && a.Address == v && len(v) <= 254
}

type Report struct {
	CaseID           string     `json:"fraud_case_id"`
	TenantID         string     `json:"-"`
	FormID           string     `json:"-"`
	SubmissionID     string     `json:"-"`
	Reference        string     `json:"reference"`
	BrandName        string     `json:"brand_name"`
	Kind             string     `json:"kind"`
	HappenedOn       string     `json:"happened_on,omitempty"`
	ContactToken     string     `json:"-"`
	LineToken        string     `json:"-"`
	DocumentsWanted  bool       `json:"documents_wanted"`
	DocumentsGivenAt *time.Time `json:"documents_given_at,omitempty"`
	DocumentsGivenBy string     `json:"documents_given_by,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
}

// Contact is read from the vault each time, never kept.
type Contact struct {
	Name  string `json:"name"`
	Phone string `json:"phone,omitempty"`
	Email string `json:"email,omitempty"`
	Line  string `json:"line,omitempty"`
}

type Repository interface {
	PutForm(ctx context.Context, f *Form) error
	Forms(ctx context.Context, tenantID string) ([]Form, error)
	// OpenForm returns an enabled form, or ErrFormNotFound.
	OpenForm(ctx context.Context, formID string) (*Form, error)
	// Sent returns the reference of an earlier sending of the same report, or "".
	Sent(ctx context.Context, tenantID, formID, submissionID string) (string, error)
	// Create returns ErrDuplicate when the submission is already there.
	Create(ctx context.Context, r *Report) error
	Get(ctx context.Context, tenantID, caseID string) (*Report, error)
	RecordView(ctx context.Context, tenantID, caseID, actor string) error
	// GiveDocuments returns ErrNoDocuments when there is nothing to give.
	GiveDocuments(ctx context.Context, tenantID, caseID, actor string) error
}
