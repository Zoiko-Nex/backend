// Package monthlymail is the email with a brand's figures of the last month,
// sent to staff the tenant names.
package monthlymail

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strings"
	"time"
)

var ErrInvalid = errors.New("invalid monthly email settings")

const (
	MaxRecipients = 10
	// MaxAttempts and RetryAfter bound how a message the mail server did not
	// take is tried again.
	MaxAttempts = 5
	RetryAfter  = 50 * time.Minute

	Sent    = "SENT"
	Failed  = "FAILED"  // tried again, up to MaxAttempts
	Refused = "REFUSED" // for good
	Unknown = "UNKNOWN" // may have arrived, so never sent again
)

// Settings say who gets a brand's figures.
type Settings struct {
	TenantID      string    `json:"-"`
	BrandID       string    `json:"brand_id"`
	BrandName     string    `json:"brand_name"`
	Recipients    []string  `json:"recipients"`
	Enabled       bool      `json:"enabled"`
	UpdatedBy     string    `json:"updated_by"`
	UpdatedAt     time.Time `json:"updated_at"`
	CorrelationID string    `json:"-"`
}

// Check cleans the settings and says what is wrong with them.
func (s *Settings) Check() error {
	s.BrandName = strings.TrimSpace(s.BrandName)
	if s.BrandName == "" || len(s.BrandName) > 200 {
		return fmt.Errorf("%w: brand_name must have 1 to 200 characters", ErrInvalid)
	}
	clean := []string{}
	for _, r := range s.Recipients {
		r = strings.ToLower(strings.TrimSpace(r))
		a, err := mail.ParseAddress(r)
		if err != nil || a.Address != r || len(r) > 254 {
			return fmt.Errorf("%w: every recipient must be one plain email address", ErrInvalid)
		}
		if !slices.Contains(clean, r) {
			clean = append(clean, r)
		}
	}
	if len(clean) > MaxRecipients || s.Enabled && len(clean) == 0 {
		return fmt.Errorf("%w: give 1 to %d recipients", ErrInvalid, MaxRecipients)
	}
	s.Recipients = clean
	return nil
}

// DueMonth is the month to send at now: the one before, from the 2nd on, in UTC
// as the figures are counted. Empty on the 1st.
func DueMonth(now time.Time) string {
	now = now.UTC()
	if now.Day() < 2 {
		return ""
	}
	return time.Date(now.Year(), now.Month()-1, 1, 0, 0, 0, 0, time.UTC).Format("2006-01")
}

// Mail is one month's email to one address.
type Mail struct {
	Month         string    `json:"month"`
	Recipient     string    `json:"recipient"`
	Status        string    `json:"status"`
	Attempts      int       `json:"attempts"`
	LastAttemptAt time.Time `json:"last_attempt_at"`
}

// Money is a month in one currency, as billing counts it.
type Money struct {
	Month      string `json:"month"`
	Currency   string `json:"currency_code"`
	Bills      int64  `json:"bills"`
	Billed     int64  `json:"billed_minor_units"`
	Tax        int64  `json:"tax_minor_units"`
	Credited   int64  `json:"credited_minor_units"`
	Debited    int64  `json:"debited_minor_units"`
	Paid       int64  `json:"paid_minor_units"`
	PaidBack   int64  `json:"paid_back_minor_units"`
	WrittenOff int64  `json:"written_off_minor_units"`
}

// Orders is a month as ordering counts it.
type Orders struct {
	Month    string `json:"month"`
	Orders   int64  `json:"orders"`
	NewLines int64  `json:"new_lines"`
}

// Figures reads a brand's month from the services that own it.
type Figures interface {
	Money(ctx context.Context, tenantID, brandID, month string) ([]Money, error)
	Orders(ctx context.Context, tenantID, brandID, month string) ([]Orders, error)
}

type Repository interface {
	// Scope names the tenant and brand that events written with ctx are for.
	Scope(ctx context.Context, tenantID, brandID string) context.Context
	// Settings answers nil when the brand has none.
	Settings(ctx context.Context, tenantID, brandID string) (*Settings, error)
	SaveSettings(ctx context.Context, s *Settings) error
	Enabled(ctx context.Context) ([]Settings, error)
	// Due lists the addresses that still need the month.
	Due(ctx context.Context, s *Settings, month string, now time.Time) ([]string, error)
	// Claim takes one address for this sender. False: another one has it.
	Claim(ctx context.Context, s *Settings, month, recipient string, now time.Time) (bool, error)
	Finish(ctx context.Context, s *Settings, month, recipient, status string) error
	// Recent lists the newest mails first.
	Recent(ctx context.Context, tenantID, brandID string) ([]Mail, error)
}
