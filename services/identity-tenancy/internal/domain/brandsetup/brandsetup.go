// Package brandsetup holds the companies behind a brand, its contacts and its
// terms (closure item 40). The company that sells, the one that provides the
// service, the one that takes payments and the one that signed with the carrier
// are stated one by one: none is assumed from another.
package brandsetup

import (
	"context"
	"errors"
	"net/mail"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	Proposed = "PROPOSED"
	Approved = "APPROVED"
	Replaced = "REPLACED"
	Rejected = "REJECTED"
)

var (
	// Roles a company can have for a brand.
	Roles = []string{"SELLER", "PROVIDER", "MERCHANT", "CARRIER_CONTRACT", "DATA_CONTROLLER"}
	// ContactKinds are what customers and authorities write to the brand about.
	ContactKinds = []string{"SUPPORT", "BILLING", "LEGAL_NOTICES", "PRIVACY"}
	// DocumentKinds are the terms the brand publishes.
	DocumentKinds = []string{"TERMS", "PRIVACY_NOTICE", "REFUND_POLICY", "ACCEPTABLE_USE"}

	ErrBrandNotFound = errors.New("this brand does not exist")
	ErrNotFound      = errors.New("this setup does not exist")
	ErrOpenProposal  = errors.New("another change is waiting for a decision: approve or reject it first")
	ErrDecided       = errors.New("this change was already decided")
	ErrSecondPerson  = errors.New("another person must approve this change: you proposed it")
)

// Invalid is a value the caller must correct.
type Invalid string

func (e Invalid) Error() string { return string(e) }

type Company struct {
	LegalName    string `json:"legal_name"`
	Address      string `json:"address"`
	Registration string `json:"registration"`
	// Proof names the signed document or register entry behind it.
	Proof string `json:"proof"`
}

type Contact struct {
	Phone string `json:"phone"`
	Email string `json:"email"`
}

type Document struct {
	Version       string `json:"version"`
	URL           string `json:"url"`
	EffectiveFrom string `json:"effective_from"`
}

// Content is one version of a brand's setup. What is left out is missing, and
// is listed as such; it is never filled in from something else.
type Content struct {
	Companies map[string]Company  `json:"companies"`
	Contacts  map[string]Contact  `json:"contacts"`
	Documents map[string]Document `json:"documents"`
}

// Check cleans the content, drops empty entries and refuses half-filled ones.
func (c *Content) Check() error {
	companies, contacts, documents := map[string]Company{}, map[string]Contact{}, map[string]Document{}
	for role, v := range c.Companies {
		if !slices.Contains(Roles, role) {
			return Invalid("unknown company role " + role)
		}
		v = Company{clean(v.LegalName), clean(v.Address), clean(v.Registration), clean(v.Proof)}
		if v == (Company{}) {
			continue
		}
		if v.LegalName == "" || v.Address == "" || v.Proof == "" {
			return Invalid(role + ": the legal name, address and proof are all needed")
		}
		if tooLong(v.LegalName, v.Address, v.Registration, v.Proof) {
			return Invalid(role + ": a value is too long")
		}
		companies[role] = v
	}
	for kind, v := range c.Contacts {
		if !slices.Contains(ContactKinds, kind) {
			return Invalid("unknown contact " + kind)
		}
		v = Contact{clean(v.Phone), clean(v.Email)}
		if v == (Contact{}) {
			continue
		}
		if a, err := mail.ParseAddress(v.Email); v.Email != "" && (err != nil || a.Address != v.Email) {
			return Invalid(kind + ": the email is not an email address")
		}
		if tooLong(v.Phone, v.Email) {
			return Invalid(kind + ": a value is too long")
		}
		contacts[kind] = v
	}
	for kind, v := range c.Documents {
		if !slices.Contains(DocumentKinds, kind) {
			return Invalid("unknown document " + kind)
		}
		v = Document{clean(v.Version), clean(v.URL), clean(v.EffectiveFrom)}
		if v == (Document{}) {
			continue
		}
		u, err := url.Parse(v.URL)
		if v.Version == "" || err != nil || u.Scheme != "https" || u.Host == "" {
			return Invalid(kind + ": a version and an https address are needed")
		}
		if _, err := time.Parse(time.DateOnly, v.EffectiveFrom); err != nil {
			return Invalid(kind + ": the date it applies from is needed")
		}
		if tooLong(v.Version, v.URL) {
			return Invalid(kind + ": a value is too long")
		}
		documents[kind] = v
	}
	if len(companies)+len(contacts)+len(documents) == 0 {
		return Invalid("nothing is filled in")
	}
	c.Companies, c.Contacts, c.Documents = companies, contacts, documents
	return nil
}

// Missing lists what a brand still needs, as "company:SELLER" and so on.
func (c Content) Missing() []string {
	out := []string{}
	for _, r := range Roles {
		if _, ok := c.Companies[r]; !ok {
			out = append(out, "company:"+r)
		}
	}
	for _, k := range ContactKinds {
		if _, ok := c.Contacts[k]; !ok {
			out = append(out, "contact:"+k)
		}
	}
	for _, k := range DocumentKinds {
		if _, ok := c.Documents[k]; !ok {
			out = append(out, "document:"+k)
		}
	}
	return out
}

func clean(s string) string { return strings.TrimSpace(s) }

func tooLong(values ...string) bool {
	return slices.ContainsFunc(values, func(v string) bool { return len(v) > 500 })
}

type Setup struct {
	ID           string     `json:"setup_id"`
	TenantID     string     `json:"-"`
	BrandID      string     `json:"brand_id"`
	Version      int        `json:"version"`
	Status       string     `json:"status"`
	Content      Content    `json:"content"`
	Reason       string     `json:"reason"`
	ProposedBy   string     `json:"proposed_by"`
	ProposedAt   time.Time  `json:"proposed_at"`
	DecidedBy    string     `json:"decided_by,omitempty"`
	DecidedAt    *time.Time `json:"decided_at,omitempty"`
	DecisionNote string     `json:"decision_note,omitempty"`
}

// Rule is the tenant's choice. The zero UpdatedAt means it was never made.
type Rule struct {
	SecondPerson bool      `json:"second_person_required"`
	Reason       string    `json:"reason,omitempty"`
	UpdatedBy    string    `json:"updated_by,omitempty"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type Repository interface {
	// Lock holds the brand for the transaction, or returns ErrBrandNotFound
	// when it is not the tenant's.
	Lock(ctx context.Context, tenantID, brandID string) error
	// List returns every version, newest first.
	List(ctx context.Context, tenantID, brandID string) ([]Setup, error)
	Create(ctx context.Context, s *Setup) error
	// Decide saves the status and the decision.
	Decide(ctx context.Context, s *Setup) error
	Rule(ctx context.Context, tenantID string) (Rule, error)
	PutRule(ctx context.Context, tenantID string, r Rule) error
	// SellingRule returns ErrBrandNotFound when the brand is not the tenant's.
	SellingRule(ctx context.Context, tenantID, brandID string) (SellingRule, error)
	PutSellingRule(ctx context.Context, tenantID, brandID string, r SellingRule) error
}
