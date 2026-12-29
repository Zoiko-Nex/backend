// Package simimport stages a carrier SIM export as a batch before any SIM
// enters stock (backend #192; MVNO-C business flows section 4): every source
// row gets an outcome, the control totals must add up, and only an approved
// batch is published.
package simimport

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
)

// Batch states.
const (
	StatusStaged   = "STAGED"
	StatusApproved = "APPROVED"
	StatusRejected = "REJECTED"
)

// Row outcomes.
const (
	OutcomeAccepted    = "ACCEPTED"
	OutcomeQuarantined = "QUARANTINED"
	OutcomeDuplicate   = "DUPLICATE"
)

// Quarantine reasons.
const (
	ReasonInvalidICCID   = "INVALID_ICCID"
	ReasonInvalidSIMType = "INVALID_SIM_TYPE"
	ReasonOtherTenant    = "HELD_BY_ANOTHER_TENANT"
	ReasonOtherBrand     = "HELD_BY_ANOTHER_BRAND"
	ReasonOnCarrierLine  = "ON_CARRIER_LINE"
	ReasonDuplicateICCID = "DUPLICATE_IN_FILE"
)

// SIM types (ordering.sim_records.sim_type).
const (
	SIMTypePhysical = "PHYSICAL"
	SIMTypeESIM     = "ESIM"
)

// MaxRows bounds one batch.
const MaxRows = 50000

var (
	ErrNotFound          = errors.New("SIM import batch not found")
	ErrReferenceConflict = errors.New("batch_reference was already used for a different file")
	ErrNotStaged         = errors.New("only a STAGED batch can be approved or rejected")
	ErrVersionConflict   = errors.New("the batch was changed by someone else; read it again")
	ErrNoteRequired      = errors.New("a note is required to approve or reject a batch")
	ErrBrandRequired     = errors.New("a brand is required: stock belongs to one brand")
	ErrInvalidBatch      = errors.New("a batch needs batch_reference, source_account, source_file_name, source_file_sha256 (64 hex), snapshot_at and 1 to 50000 rows")
	ErrInvalidOutcome    = errors.New("outcome must be ACCEPTED, QUARANTINED or DUPLICATE")
)

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// SourceRow is one row of the carrier export, as given.
type SourceRow struct {
	ICCID          string `json:"iccid"`
	EID            string `json:"eid,omitempty"`
	SIMType        string `json:"sim_type"`
	ProviderStatus string `json:"provider_status,omitempty"`
	// OnCarrierLine: the carrier's own line report lists this SIM on a line, so
	// it is not free stock. ProviderStatus is then the line's state.
	OnCarrierLine bool `json:"on_carrier_line,omitempty"`
}

// Row is one staged row and its outcome.
type Row struct {
	RowID          string `json:"row_id"`
	RowNumber      int    `json:"row_number"`
	ICCID          string `json:"iccid"`
	EID            string `json:"eid,omitempty"`
	SIMType        string `json:"sim_type"`
	ProviderStatus string `json:"provider_status,omitempty"`
	Outcome        string `json:"outcome"`
	Reason         string `json:"reason,omitempty"`
}

// Batch is one staged carrier export.
type Batch struct {
	BatchID            string     `json:"batch_id"`
	TenantID           string     `json:"-"`
	BrandID            string     `json:"brand_id"`
	BatchReference     string     `json:"batch_reference"`
	SourceAccount      string     `json:"source_account"`
	SourceFileName     string     `json:"source_file_name"`
	SourceFileSHA256   string     `json:"source_file_sha256"`
	SnapshotAt         time.Time  `json:"snapshot_at"`
	JurisdictionCode   string     `json:"jurisdiction_code"`
	TotalRows          int        `json:"total_rows"`
	AcceptedRows       int        `json:"accepted_rows"`
	QuarantinedRows    int        `json:"quarantined_rows"`
	DuplicateRows      int        `json:"duplicate_rows"`
	PublishedRows      *int       `json:"published_rows"`
	AlreadyHeldRows    *int       `json:"already_held_rows"`
	RefusedOtherTenant *int       `json:"refused_other_tenant"`
	Status             string     `json:"status"`
	StagedBy           string     `json:"staged_by"`
	DecidedBy          string     `json:"decided_by,omitempty"`
	DecidedAt          *time.Time `json:"decided_at"`
	DecisionNote       string     `json:"decision_note,omitempty"`
	Version            int        `json:"version"`
	CreatedAt          time.Time  `json:"created_at"`
}

// Validate checks a batch's header before its rows are classified.
func (b *Batch) Validate(rows int) error {
	b.BatchReference = strings.TrimSpace(b.BatchReference)
	b.SourceAccount = strings.TrimSpace(b.SourceAccount)
	b.SourceFileName = strings.TrimSpace(b.SourceFileName)
	b.SourceFileSHA256 = strings.ToLower(strings.TrimSpace(b.SourceFileSHA256))
	if b.BatchReference == "" || b.SourceAccount == "" || b.SourceFileName == "" ||
		!sha256Hex.MatchString(b.SourceFileSHA256) || b.SnapshotAt.IsZero() || rows < 1 || rows > MaxRows {
		return ErrInvalidBatch
	}
	return nil
}

// Classify gives every source row its outcome. otherTenant and otherBrand hold
// the ICCIDs (digits only) another tenant, or another brand of this tenant,
// already holds. The first occurrence of an ICCID is judged on its merits; any
// later one is a DUPLICATE. Rows are numbered from 1 in file order.
func Classify(src []SourceRow, otherTenant, otherBrand map[string]bool) []Row {
	seen := map[string]bool{}
	out := make([]Row, 0, len(src))
	for i, s := range src {
		r := Row{RowNumber: i + 1, ICCID: strings.TrimSpace(s.ICCID), EID: strings.TrimSpace(s.EID),
			SIMType: strings.ToUpper(strings.TrimSpace(s.SIMType)), ProviderStatus: strings.TrimSpace(s.ProviderStatus)}
		iccid, ok := NormalizeICCID(r.ICCID)
		switch {
		case !ok:
			r.Outcome, r.Reason = OutcomeQuarantined, ReasonInvalidICCID
		case seen[iccid]:
			r.ICCID, r.Outcome, r.Reason = iccid, OutcomeDuplicate, ReasonDuplicateICCID
		case r.SIMType != SIMTypePhysical && r.SIMType != SIMTypeESIM:
			seen[iccid] = true
			r.ICCID, r.Outcome, r.Reason = iccid, OutcomeQuarantined, ReasonInvalidSIMType
		case otherTenant[iccid]:
			seen[iccid] = true
			r.ICCID, r.Outcome, r.Reason = iccid, OutcomeQuarantined, ReasonOtherTenant
		case otherBrand[iccid]:
			seen[iccid] = true
			r.ICCID, r.Outcome, r.Reason = iccid, OutcomeQuarantined, ReasonOtherBrand
		case s.OnCarrierLine:
			seen[iccid] = true
			r.ICCID, r.Outcome, r.Reason = iccid, OutcomeQuarantined, ReasonOnCarrierLine
		default:
			seen[iccid] = true
			r.ICCID, r.Outcome = iccid, OutcomeAccepted
		}
		out = append(out, r)
	}
	return out
}

// Totals counts the rows by outcome.
func Totals(rows []Row) (accepted, quarantined, duplicate int) {
	for _, r := range rows {
		switch r.Outcome {
		case OutcomeAccepted:
			accepted++
		case OutcomeQuarantined:
			quarantined++
		case OutcomeDuplicate:
			duplicate++
		}
	}
	return
}

// NormalizeICCID keeps the digits of an ICCID (spaces and dashes allowed) and
// checks its length: 18 to 22 digits, as the SIM import requires.
func NormalizeICCID(raw string) (string, bool) {
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-':
		default:
			return "", false
		}
	}
	d := b.String()
	return d, len(d) >= 18 && len(d) <= 22
}

// ValidOutcome reports whether o is a row outcome.
func ValidOutcome(o string) bool {
	return o == OutcomeAccepted || o == OutcomeQuarantined || o == OutcomeDuplicate
}

// Repository stores batches and their rows. Every method is scoped to one
// tenant and one brand: another brand's batch, even of the same tenant, is
// not found.
type Repository interface {
	// Create stores a batch and its rows. ErrReferenceConflict when the
	// brand has used the reference.
	Create(ctx context.Context, b *Batch, rows []Row) error
	GetByID(ctx context.Context, tenantID, brandID, batchID string) (*Batch, error)
	GetByReference(ctx context.Context, tenantID, brandID, reference string) (*Batch, error)
	List(ctx context.Context, tenantID, brandID string, limit int) ([]Batch, error)
	Rows(ctx context.Context, tenantID, brandID, batchID, outcome string, limit, offset int) ([]Row, error)
	// AcceptedAfter returns up to limit ACCEPTED rows of the batch whose ICCID
	// sorts after afterICCID, in ascending ICCID order, for publication: every
	// publication then writes ICCIDs in one global order.
	AcceptedAfter(ctx context.Context, tenantID, brandID, batchID, afterICCID string, limit int) ([]Row, error)
	// Decide writes the decision (and publication counts) when the stored
	// version still equals b.Version and the batch is STAGED.
	Decide(ctx context.Context, b *Batch) error
}
