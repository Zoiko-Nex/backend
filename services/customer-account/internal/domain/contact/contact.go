// Package contact holds the rules for a customer's contact details and
// addresses. The details are in identity-tenancy's personal data vault
// (ZN-ADR-013); a row here carries the vault token and a masked hint.
package contact

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"time"
)

var (
	ErrInvalid   = errors.New("invalid contact detail")
	ErrNotFound  = errors.New("not found")
	ErrExists    = errors.New("the customer already has one of this type: replace it instead")
	ErrConflict  = errors.New("it was changed meanwhile: read it again")
	ErrErased    = errors.New("the customer's details were erased")
	ErrVerified  = errors.New("the email is already verified")
	ErrTooSoon   = errors.New("a code was sent less than a minute ago")
	ErrWrongCode = errors.New("the code is wrong, expired or used up: send a new one")
	// ErrNoticeRequired: 47 CFR 64.2010(f). The customer must be told at once
	// when an address of record is created or changed, except when service
	// starts. No notice channel is approved yet (CL05-05), so it is refused.
	ErrNoticeRequired = errors.New("the customer has service, and the notice the FCC requires for this change (47 CFR 64.2010(f)) is not available yet")
	// ErrSharedParty: another customer record uses the same person's details.
	ErrSharedParty = errors.New("another customer that is not erased has the same party: its details would be erased too")
)

const (
	TypeEmail = "EMAIL"

	StatusActive = "ACTIVE"

	CodeLifetime = 15 * time.Minute
	CodeInterval = time.Minute
	CodeAttempts = 5

	// EarlierContactPeriod: for this long after an email is replaced, security
	// notices go to the earlier one, so whoever changed it cannot intercept
	// them. 30 days as in the FCC's definition of an address of record
	// (47 CFR 64.2003).
	EarlierContactPeriod = 30 * 24 * time.Hour
)

var (
	phoneTypes   = map[string]bool{"MOBILE": true, "PHONE": true, "WHATSAPP": true}
	addressTypes = map[string]bool{"BILLING": true, "SHIPPING": true, "BUSINESS": true, "RESIDENTIAL": true}

	e164      = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)
	countryRe = regexp.MustCompile(`^[A-Z]{2}$`)
	usState   = regexp.MustCompile(`^[A-Z]{2}$`)
	usZIP     = regexp.MustCompile(`^[0-9]{5}(-[0-9]{4})?$`)
)

// Holder is the customer whose details are handled.
type Holder struct {
	CustomerID, PartyID, TenantID, BrandID string
	LifecycleStatus                        string
	Erased                                 bool
}

// MayChange refuses a change that needs the notice of 47 CFR 64.2010(f).
func (h Holder) MayChange() error {
	if h.Erased {
		return ErrErased
	}
	if h.LifecycleStatus == "ACTIVE" || h.LifecycleStatus == "SUSPENDED" {
		return ErrNoticeRequired
	}
	return nil
}

// Method is one email or phone number.
type Method struct {
	ID         string     `json:"contact_method_id"`
	Type       string     `json:"contact_type"`
	Masked     string     `json:"masked_value"`
	Verified   bool       `json:"is_verified"`
	VerifiedAt *time.Time `json:"verified_at,omitempty"`
	Status     string     `json:"status"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
	Version    int        `json:"version"`
	CreatedAt  time.Time  `json:"created_at"`
	CreatedBy  string     `json:"created_by"`

	Token      string     `json:"-"`
	EvidenceID string     `json:"evidence_id,omitempty"`
	CodeSentAt *time.Time `json:"-"`
}

// Address is one postal address. Street and city are in the vault only.
type Address struct {
	ID          string     `json:"address_id"`
	Type        string     `json:"address_type"`
	CountryCode string     `json:"country_code"`
	State       string     `json:"state,omitempty"`
	PostalCode  string     `json:"postal_code,omitempty"`
	Status      string     `json:"status"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
	Version     int        `json:"version"`
	CreatedAt   time.Time  `json:"created_at"`
	CreatedBy   string     `json:"created_by"`

	Token      string `json:"-"`
	EvidenceID string `json:"evidence_id,omitempty"`
}

// CleanMethod checks a contact and returns it with the vault field it is kept
// in and the hint to show.
func CleanMethod(kind, value string) (clean, field, masked string, err error) {
	value = strings.TrimSpace(value)
	switch {
	case kind == TypeEmail:
		a, err := mail.ParseAddress(value)
		if err != nil || a.Address != value || len(value) > 254 {
			return "", "", "", fmt.Errorf("%w: the email address is not valid", ErrInvalid)
		}
		at := strings.LastIndex(value, "@")
		return value, "email", value[:1] + "***" + value[at:], nil
	case phoneTypes[kind]:
		if !e164.MatchString(value) {
			return "", "", "", fmt.Errorf("%w: write the number with + and the country code", ErrInvalid)
		}
		return value, "phone", "***" + value[len(value)-4:], nil
	}
	return "", "", "", fmt.Errorf("%w: contact_type must be EMAIL, MOBILE, PHONE or WHATSAPP", ErrInvalid)
}

// AddressInput is an address as given.
type AddressInput struct {
	Type        string `json:"address_type"`
	Line1       string `json:"address_line_1"`
	Line2       string `json:"address_line_2"`
	City        string `json:"city"`
	State       string `json:"state"`
	PostalCode  string `json:"postal_code"`
	CountryCode string `json:"country_code"`
}

// Clean checks the address and returns its row and the fields for the vault.
func (in AddressInput) Clean() (*Address, map[string]string, error) {
	for _, p := range []*string{&in.Type, &in.Line1, &in.Line2, &in.City, &in.State, &in.PostalCode, &in.CountryCode} {
		*p = strings.TrimSpace(*p)
	}
	in.CountryCode = strings.ToUpper(in.CountryCode)
	switch {
	case !addressTypes[in.Type]:
		return nil, nil, fmt.Errorf("%w: address_type must be BILLING, SHIPPING, BUSINESS or RESIDENTIAL", ErrInvalid)
	case in.Line1 == "" || in.City == "":
		return nil, nil, fmt.Errorf("%w: address_line_1 and city are required", ErrInvalid)
	case !countryRe.MatchString(in.CountryCode):
		return nil, nil, fmt.Errorf("%w: country_code must be two letters, such as US", ErrInvalid)
	case len(in.State) > 100 || len(in.PostalCode) > 20:
		return nil, nil, fmt.Errorf("%w: state or postal_code is too long", ErrInvalid)
	}
	if in.CountryCode == "US" {
		in.State = strings.ToUpper(in.State)
		if !usState.MatchString(in.State) || !usZIP.MatchString(in.PostalCode) {
			return nil, nil, fmt.Errorf("%w: a US address needs a two-letter state and a ZIP code", ErrInvalid)
		}
	}
	return &Address{Type: in.Type, CountryCode: in.CountryCode, State: in.State, PostalCode: in.PostalCode},
		map[string]string{"address_line_1": in.Line1, "address_line_2": in.Line2, "city": in.City,
			"state": in.State, "postal_code": in.PostalCode, "country_code": in.CountryCode}, nil
}

// Repository stores the rows. Every method runs in the caller's transaction.
type Repository interface {
	// Lock returns the customer, locked until the transaction ends.
	Lock(ctx context.Context, tenantID, customerID string) (*Holder, error)

	ListMethods(ctx context.Context, h *Holder) ([]Method, error)
	AddMethod(ctx context.Context, h *Holder, m *Method, actor string) error
	// EndMethod marks the current contact REPLACED. ErrConflict when version is stale.
	EndMethod(ctx context.Context, h *Holder, id string, version int, actor string) error
	SaveCode(ctx context.Context, h *Holder, id, hash string, sentAt time.Time, actor string) error
	// UseAttempt counts one try and returns the code's hash, "" when no try is left.
	UseAttempt(ctx context.Context, h *Holder, id string, at time.Time) (string, error)
	// MarkVerified fails with ErrWrongCode when hash is no longer the current code.
	MarkVerified(ctx context.Context, h *Holder, id, hash, evidenceID, actor string, at time.Time) error

	ListAddresses(ctx context.Context, h *Holder) ([]Address, error)
	AddAddress(ctx context.Context, h *Holder, a *Address, actor string) error
	EndAddress(ctx context.Context, h *Holder, id string, version int, actor string) error

	// Shared reports whether another customer that is not erased has the party.
	Shared(ctx context.Context, h *Holder) (bool, error)
	// Tokens returns every vault token of the party.
	Tokens(ctx context.Context, h *Holder) ([]string, error)
	// Clear blanks what is readable in the rows and marks them ERASED.
	Clear(ctx context.Context, h *Holder, actor string) error
}
