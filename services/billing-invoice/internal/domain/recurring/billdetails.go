package recurring

import (
	"net/mail"
	"strings"
	"time"
)

// BillDetails is who a brand's bills come from. BrandName is what the customer
// knows; LegalName is the company that sells the service, which the tenant takes
// from its signed terms. Neither is ever filled in for them.
type BillDetails struct {
	ID           string    `json:"details_id"`
	TenantID     string    `json:"-"`
	BrandID      string    `json:"brand_id"`
	Version      int       `json:"details_version"`
	BrandName    string    `json:"brand_name"`
	LegalName    string    `json:"legal_name"`
	Address      string    `json:"address"`
	SupportPhone string    `json:"support_phone"`
	SupportEmail string    `json:"support_email"`
	Website      string    `json:"website"`
	Note         string    `json:"note"`
	Logo         []byte    `json:"logo"` // a PNG, or empty
	PublishedBy  string    `json:"published_by"`
	Reason       string    `json:"reason"`
	CreatedAt    time.Time `json:"created_at"`
}

// Validate trims the details and checks a bill can be made with them.
func (d *BillDetails) Validate() error {
	for _, f := range []struct {
		name     string
		value    *string
		max      int
		required bool
	}{
		{"brand_name", &d.BrandName, 200, true},
		{"legal_name", &d.LegalName, 200, true},
		{"address", &d.Address, 500, true},
		{"support_phone", &d.SupportPhone, 50, false},
		{"support_email", &d.SupportEmail, 255, false},
		{"website", &d.Website, 255, false},
		{"note", &d.Note, 2000, false},
		{"reason", &d.Reason, 1000, true},
	} {
		*f.value = strings.TrimSpace(*f.value)
		if f.required && *f.value == "" {
			return Invalid("%s is required", f.name)
		}
		if len([]rune(*f.value)) > f.max {
			return Invalid("%s is longer than %d characters", f.name, f.max)
		}
	}
	if d.SupportPhone == "" && d.SupportEmail == "" {
		return Invalid("support_phone or support_email is required: a customer must be able to ask about a bill")
	}
	if a, err := mail.ParseAddress(d.SupportEmail); d.SupportEmail != "" && (err != nil || a.Address != d.SupportEmail) {
		return Invalid("support_email is not an email address")
	}
	return nil
}

// DetailsFor picks the version a bill carries from a brand's versions, newest
// first: the one in force when it was issued. A bill issued before the brand had
// any carries the first.
func DetailsFor(versions []BillDetails, issuedAt *time.Time) *BillDetails {
	if len(versions) == 0 {
		return nil
	}
	if issuedAt == nil {
		return &versions[0]
	}
	for i := range versions {
		if !versions[i].CreatedAt.After(*issuedAt) {
			return &versions[i]
		}
	}
	return &versions[len(versions)-1]
}
