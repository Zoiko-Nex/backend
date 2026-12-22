// Package stockcount records physical SIM stock counts and their
// reconciliation against the brand's SIM records and custody (issue #192).
//
// A count is a complete count of one location of one brand. It is compared,
// once and in one snapshot, with what ZoikoNex holds, and the differences are
// kept as findings. Nothing about a SIM is ever changed by a count: status,
// provider verification, reservation and custody are only read. Counts, their
// lines and their findings are immutable (migration 000013).
package stockcount

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"zoikonex/order-management-provisioning/internal/domain/custody"
	"zoikonex/order-management-provisioning/internal/domain/simimport"
)

// MaxLines is the most ICCIDs one count may hold (the SIM import's limit).
const MaxLines = 50000

// Line outcomes.
const (
	LineValid     = "VALID"
	LineInvalid   = "INVALID"
	LineDuplicate = "DUPLICATE"
)

// Finding categories.
const (
	InvalidICCID           = "INVALID_ICCID"
	DuplicateInCount       = "DUPLICATE_IN_COUNT"
	CountedNotRegistered   = "COUNTED_NOT_REGISTERED"
	CountedCustodyMismatch = "COUNTED_CUSTODY_MISMATCH"
	RegisteredNotCounted   = "REGISTERED_NOT_COUNTED"
	InStockNotVerified     = "IN_STOCK_NOT_VERIFIED"
	LostOrRetiredAssigned  = "LOST_OR_RETIRED_ASSIGNED"
)

// Categories lists every finding category, in report order.
var Categories = []string{InvalidICCID, DuplicateInCount, CountedNotRegistered, CountedCustodyMismatch,
	RegisteredNotCounted, InStockNotVerified, LostOrRetiredAssigned}

// Finding scopes: LOCATION findings are about the counted location; BRAND
// findings are about the whole brand's stock, whatever was counted.
const (
	ScopeLocation = "LOCATION"
	ScopeBrand    = "BRAND"
)

const (
	maxReference  = 200
	maxCountedBy  = 255
	maxLocation   = 100
	maxSubmitted  = 64
	statusDefault = "RECONCILED"
)

var (
	ErrBrandRequired      = errors.New("a brand is required: a stock count belongs to one brand's stock")
	ErrInvalidCount       = errors.New("invalid stock count")
	ErrControlTotal       = errors.New("declared_total does not match the number of ICCIDs submitted")
	ErrTooManyLines       = errors.New("a stock count holds between 1 and 50000 ICCIDs")
	ErrReferenceConflict  = errors.New("count_reference is already used by another stock count of this brand with a different payload")
	ErrNotFound           = errors.New("stock count not found")
	ErrInvalidFilter      = errors.New("unknown filter value")
	ErrNotRepeatableRead  = errors.New("stock count reconciliation must run in a REPEATABLE READ transaction")
	errInvalidLocationMsg = "location_code must be 1-100 printable ASCII characters"
)

// ValidBrand reports whether id names a brand (the custody rule).
func ValidBrand(id string) bool { return custody.ValidBrand(id) }

// Submission is one stock count as submitted.
type Submission struct {
	CountReference string    `json:"count_reference"`
	LocationCode   string    `json:"location_code"`
	CountedBy      string    `json:"counted_by"`
	CountedAt      time.Time `json:"counted_at"`
	DeclaredTotal  int       `json:"declared_total"`
	ICCIDs         []string  `json:"iccids"`
}

// NormalizeLocation is the stable form of a location code: trimmed and
// upper-cased, printable ASCII only. Custody locations are compared in the
// same form (upper(btrim(custody_location))).
func NormalizeLocation(raw string) (string, bool) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" || len(s) > maxLocation {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return "", false
		}
	}
	return s, true
}

// Validate checks the submission against the clock and puts its header in
// stable form. It returns ErrControlTotal or ErrTooManyLines for those
// failures, and an error wrapping ErrInvalidCount otherwise.
func (s *Submission) Validate(now time.Time) error {
	if n := len(s.ICCIDs); n < 1 || n > MaxLines {
		return ErrTooManyLines
	}
	if s.DeclaredTotal != len(s.ICCIDs) {
		return ErrControlTotal
	}
	s.CountReference = strings.TrimSpace(s.CountReference)
	s.CountedBy = strings.TrimSpace(s.CountedBy)
	switch {
	case s.CountReference == "" || utf8.RuneCountInString(s.CountReference) > maxReference:
		return invalid("count_reference is required (at most 200 characters)")
	case s.CountedBy == "" || utf8.RuneCountInString(s.CountedBy) > maxCountedBy:
		return invalid("counted_by is required (at most 255 characters)")
	case s.CountedAt.IsZero():
		return invalid("counted_at is required")
	case s.CountedAt.After(now):
		return invalid("counted_at is in the future")
	}
	loc, ok := NormalizeLocation(s.LocationCode)
	if !ok {
		return invalid(errInvalidLocationMsg)
	}
	s.LocationCode = loc
	s.CountedAt = s.CountedAt.UTC()
	return nil
}

func invalid(msg string) error { return &invalidError{msg} }

type invalidError struct{ msg string }

func (e *invalidError) Error() string   { return e.msg }
func (e *invalidError) Is(t error) bool { return t == ErrInvalidCount }

// Fingerprint identifies a validated submission's payload: the same reference
// with the same fingerprint is a replay; with another, a conflict. ICCIDs are
// taken exactly as submitted.
func (s *Submission) Fingerprint() string {
	b, _ := json.Marshal(struct {
		R string   `json:"r"`
		L string   `json:"l"`
		B string   `json:"b"`
		A string   `json:"a"`
		T int      `json:"t"`
		I []string `json:"i"`
	}{s.CountReference, s.LocationCode, s.CountedBy, s.CountedAt.UTC().Format(time.RFC3339Nano), s.DeclaredTotal, s.ICCIDs})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Line is one counted ICCID.
type Line struct {
	LineNumber     int    `json:"line_number"`
	SubmittedICCID string `json:"submitted_iccid"`
	ICCID          string `json:"iccid"`
	Outcome        string `json:"outcome"`
}

// Classify gives every submitted ICCID its outcome, with the SIM import's
// ICCID rule (simimport.NormalizeICCID): INVALID when it is not an ICCID,
// VALID for the first line of each ICCID, DUPLICATE for its later lines.
func Classify(iccids []string) []Line {
	out := make([]Line, len(iccids))
	seen := make(map[string]bool, len(iccids))
	for i, raw := range iccids {
		l := Line{LineNumber: i + 1, SubmittedICCID: truncate(raw, maxSubmitted)}
		key, ok := simimport.NormalizeICCID(raw)
		switch {
		case !ok:
			l.Outcome = LineInvalid
		case seen[key]:
			l.ICCID, l.Outcome = key, LineDuplicate
		default:
			seen[key] = true
			l.ICCID, l.Outcome = key, LineValid
		}
		out[i] = l
	}
	return out
}

func truncate(s string, n int) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "?")
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// Totals are a count's line totals.
type Totals struct {
	LineCount      int `json:"line_count"`
	ValidLines     int `json:"valid_lines"`
	InvalidLines   int `json:"invalid_lines"`
	DuplicateLines int `json:"duplicate_lines"`
	DistinctICCIDs int `json:"distinct_iccids"`
}

// Count is one reconciled stock count.
type Count struct {
	CountID        string         `json:"count_id"`
	TenantID       string         `json:"tenant_id"`
	BrandID        string         `json:"brand_id"`
	CountReference string         `json:"count_reference"`
	LocationCode   string         `json:"location_code"`
	CountedBy      string         `json:"counted_by"`
	CountedAt      time.Time      `json:"counted_at"`
	DeclaredTotal  int            `json:"declared_total"`
	PayloadSHA256  string         `json:"payload_sha256"`
	Totals         Totals         `json:"totals"`
	Findings       map[string]int `json:"findings"`
	Status         string         `json:"status"`
	ReconciledAt   time.Time      `json:"reconciled_at"`
	CreatedBy      string         `json:"created_by"`
	CreatedAt      time.Time      `json:"created_at"`
}

// NewCount is the count a validated submission becomes, before reconciliation.
func NewCount(tenantID, brandID, actor string, s *Submission, reconciledAt time.Time) *Count {
	return &Count{TenantID: tenantID, BrandID: brandID, CountReference: s.CountReference, LocationCode: s.LocationCode,
		CountedBy: s.CountedBy, CountedAt: s.CountedAt, DeclaredTotal: s.DeclaredTotal, PayloadSHA256: s.Fingerprint(),
		Status: statusDefault, ReconciledAt: reconciledAt.UTC(), CreatedBy: actor, Findings: map[string]int{}}
}

// Observed is the brand's SIM as seen when the count was reconciled.
type Observed struct {
	Status               string  `json:"status"`
	ProviderVerification string  `json:"provider_verification"`
	CustodyState         string  `json:"custody_state"`
	CustodyLocation      string  `json:"custody_location"`
	SIMType              string  `json:"sim_type"`
	Assigned             bool    `json:"assigned"`
	OrderID              *string `json:"order_id,omitempty"`
}

// Finding is one difference between the count and what ZoikoNex holds.
type Finding struct {
	FindingID   string    `json:"finding_id"`
	Category    string    `json:"category"`
	Scope       string    `json:"scope"`
	ICCID       string    `json:"iccid"`
	LineNumbers []int32   `json:"line_numbers"`
	SIMID       *string   `json:"sim_id,omitempty"`
	Observed    *Observed `json:"observed,omitempty"`
}

// ValidCategory reports whether c is a finding category.
func ValidCategory(c string) bool {
	for _, k := range Categories {
		if k == c {
			return true
		}
	}
	return false
}

// ValidScope reports whether s is a finding scope.
func ValidScope(s string) bool { return s == ScopeLocation || s == ScopeBrand }

// ValidOutcome reports whether o is a line outcome.
func ValidOutcome(o string) bool { return o == LineValid || o == LineInvalid || o == LineDuplicate }

// ValidID reports whether id is a count id.
func ValidID(id string) bool {
	_, err := uuid.Parse(id)
	return err == nil
}

// Repository stores counts. Every method is scoped to one tenant and brand:
// another tenant's or brand's count is never found.
type Repository interface {
	// Reconcile compares the lines with the brand's SIM records and custody,
	// and stores the count, its lines and its findings, in the caller's
	// REPEATABLE READ transaction. It fills the count's id, totals and finding
	// totals. It returns ErrReferenceConflict if the reference is taken.
	Reconcile(ctx context.Context, c *Count, lines []Line) error
	GetByID(ctx context.Context, tenantID, brandID, countID string) (*Count, error)
	GetByReference(ctx context.Context, tenantID, brandID, reference string) (*Count, error)
	List(ctx context.Context, tenantID, brandID, locationCode string, limit, offset int) ([]Count, error)
	Lines(ctx context.Context, tenantID, brandID, countID, outcome string, limit, offset int) ([]Line, error)
	Findings(ctx context.Context, tenantID, brandID, countID, category, scope string, limit, offset int) ([]Finding, error)
}
