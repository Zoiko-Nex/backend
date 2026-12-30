// Package piivault holds the rules of the personal data vault (ZN-ADR-013).
//
// Domain tables keep an opaque pii_token; the details live here, encrypted with
// a data key (DEK) of the subject's own. Destroying that key on an erasure
// request makes every detail of the subject unreadable, backups included, while
// the records that carry the token stay intact.
package piivault

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

var (
	ErrNotFound       = errors.New("pii_token not found")
	ErrShredded       = errors.New("the subject's details were erased")
	ErrInvalid        = errors.New("invalid request")
	ErrPurpose        = errors.New("unknown purpose")
	ErrKeyUnavailable = errors.New("the key service cannot be used")
)

const (
	StatusActive   = "ACTIVE"
	StatusShredded = "SHREDDED"

	maxFieldLength = 500
)

// Fields are details by field name.
type Fields map[string]string

var (
	names   = []string{"first_name", "middle_name", "last_name", "legal_name"}
	contact = []string{"email", "phone"}
	address = []string{"address_line_1", "address_line_2", "city", "state", "postal_code", "country_code"}
	// Sensitive details: readable for KYC and regulatory purposes only.
	sensitive = []string{"date_of_birth", "nationality", "place_of_birth", "tax_id", "national_id"}

	allFields = slices.Concat(names, contact, address, sensitive)
)

// purposes are the consent scopes a read may declare and the fields each may
// see (ZN-ADR-013 section 7). Billing reads a name and address for an invoice;
// a security alert or a message about the service needs a way to reach the customer
// and nothing else.
var purposes = map[string][]string{
	"billing":         slices.Concat(names, address),
	"customer_care":   slices.Concat(names, contact, address),
	"dispute":         slices.Concat(names, contact, address),
	"security_alert":  contact,
	"service_message": contact,
	"kyc":             allFields,
	"regulatory":      allFields,
}

// Purposes lists the purposes a read may declare, sorted.
func Purposes() []string {
	out := make([]string, 0, len(purposes))
	for p := range purposes {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// Readable returns the fields a purpose may see.
func Readable(purpose string) ([]string, error) {
	f, ok := purposes[purpose]
	if !ok {
		return nil, fmt.Errorf("%w: use one of %s", ErrPurpose, strings.Join(Purposes(), ", "))
	}
	return f, nil
}

// Clean trims the fields, drops empty ones and refuses unknown or oversized
// ones. The messages name the field, never its value.
func Clean(in Fields) (Fields, error) {
	out := Fields{}
	for k, v := range in {
		if !slices.Contains(allFields, k) {
			return nil, fmt.Errorf("%w: unknown field %q", ErrInvalid, k)
		}
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		if len(v) > maxFieldLength {
			return nil, fmt.Errorf("%w: field %q is longer than %d bytes", ErrInvalid, k, maxFieldLength)
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no field given", ErrInvalid)
	}
	return out, nil
}

// reasonPattern keeps free text, which could itself be personal data, out of
// the erasure record.
var reasonPattern = regexp.MustCompile(`^[A-Z][A-Z_]{2,49}$`)

// ValidReason reports whether reason is a reason code such as ERASURE_REQUEST.
func ValidReason(reason string) bool { return reasonPattern.MatchString(reason) }

// Subject is whose details are held.
type Subject struct {
	ID         string
	TenantID   string
	BrandID    string
	SubjectID  string
	WrappedDEK string // empty before the first store and after erasure
	Status     string
	ShreddedAt *time.Time
}

// KeyName names the subject's own key in the key service.
func (s Subject) KeyName() string { return "pii-" + s.TenantID + "-" + s.SubjectID }

// IndexKeyName names the tenant's key for the search index. Rotating or losing it
// means every subject must be indexed again.
func IndexKeyName(tenantID string) string { return "pii-index-" + tenantID }

// Record is one stored set of details, each field encrypted.
type Record struct {
	Token     string
	Fields    map[string]string // base64(nonce || ciphertext) by field name
	CreatedAt time.Time
	Subject   Subject
}

// Repository stores subjects and records. Methods run in the caller's
// transaction when there is one.
type Repository interface {
	// LockSubject returns the subject, created if new, locked until the
	// transaction ends.
	LockSubject(ctx context.Context, tenantID, brandID, subjectID, actor string) (*Subject, error)
	SetWrappedDEK(ctx context.Context, s *Subject, actor string) error
	Create(ctx context.Context, r *Record, actor string) error
	// Index makes the record findable by the terms, given with their digests.
	Index(ctx context.Context, r *Record, terms []Term, digests []string) error
	// Find returns the tokens of the tenant's records that have at least need of
	// the digests, MaxMatches at most.
	Find(ctx context.Context, tenantID, field string, digests []string, need int) ([]string, error)
	// Get returns nil when the tenant has no such token.
	Get(ctx context.Context, tenantID, token string) (*Record, error)
	Shred(ctx context.Context, s *Subject, reason, evidenceID, actor string) error
}

// KeyService wraps data keys with a key per subject that never leaves it.
type KeyService interface {
	CreateKey(ctx context.Context, name string) error
	Wrap(ctx context.Context, name string, dek []byte) (string, error)
	Unwrap(ctx context.Context, name, wrapped string) ([]byte, error)
	// Digests answers a keyed digest of each input, in order.
	Digests(ctx context.Context, name string, inputs []string) ([]string, error)
	// DestroyKey succeeds when the key is already gone.
	DestroyKey(ctx context.Context, name string) error
}
