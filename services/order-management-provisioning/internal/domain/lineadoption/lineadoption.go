// Package lineadoption records lines that were live at the carrier before
// ZoikoNex (issue #193). A carrier line report is checked line by line against
// the carrier's own record; staff say whose each line is; then all lines that
// are ready are recorded at once. Nothing is sent to the carrier or charged.
package lineadoption

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"zoikonex/order-management-provisioning/internal/domain/sim"
	"zoikonex/order-management-provisioning/internal/domain/simimport"
)

// Batch statuses.
const (
	Staged   = "STAGED"
	Adopted  = "ADOPTED"
	Replaced = "REPLACED" // a newer report took its place
	Rejected = "REJECTED"
	Undone   = "UNDONE"
)

// Outcomes of a line.
const (
	AdoptActive    = "ADOPT_ACTIVE"
	AdoptSuspended = "ADOPT_SUSPENDED"
	AlreadyHeld    = "ALREADY_HELD" // a line ZoikoNex holds, and in the same state
	Deactivated    = "DEACTIVATED"
	Exception      = "EXCEPTION"
)

// Reasons for an exception.
const (
	InvalidSIM           = "INVALID_SIM_NUMBER"
	InvalidNumber        = "INVALID_PHONE_NUMBER"
	Repeated             = "REPEATED_ON_REPORT"
	OtherTenant          = "HELD_BY_ANOTHER_TENANT"
	OtherBrand           = "HELD_BY_ANOTHER_BRAND"
	SIMInUse             = "SIM_IN_USE"
	NumberInUse          = "NUMBER_ON_ANOTHER_LINE"
	StateDiffers         = "STATE_DIFFERS_FROM_OURS"
	UnknownState         = "UNKNOWN_STATE"
	NotChecked           = "NOT_CHECKED"
	NotAtCarrier         = "NOT_FOUND_AT_CARRIER"
	CarrierDiffers       = "CARRIER_RECORD_DIFFERS"
	PlanNotRegistered    = "PLAN_NOT_REGISTERED"
	PlanNotChosen        = "PLAN_NOT_CHOSEN"
	SIMTypeUnknown       = "SIM_TYPE_UNKNOWN"
	OwnerMissing         = "NO_OWNER"
	HeldActive           = "LINE_ACTIVE"    // what we hold; never a reason
	HeldSuspended        = "LINE_SUSPENDED" // likewise
	CarrierNotFound      = "NOT_FOUND"
	carrierActive        = "ACTIVE"
	carrierSuspended     = "SUSPENDED"
	reportActive         = "ACTIVE"
	reportSuspended      = "SUSPEND"
	reportDeactivated    = "DEACTIVATED"
	MaxLines             = 5000
	MaxReportAge         = 2 // days
	CheckValid           = 24 * time.Hour
	SourceSystem         = "LINE_ADOPTION"
	EventBatchStaged     = "ordering.line_adoption.staged.v1"
	EventBatchAdopted    = "ordering.line_adoption.adopted.v1"
	EventBatchRejected   = "ordering.line_adoption.rejected.v1"
	EventBatchUndone     = "ordering.line_adoption.undone.v1"
	EventLineAdopted     = "ordering.line.adopted.v1"
	EventLineAdoptUndone = "ordering.line.adoption_undone.v1"
)

var (
	ErrNotFound    = errors.New("not found")
	ErrInvalid     = errors.New("invalid line adoption")
	ErrConflict    = errors.New("not possible now")
	ErrStale       = errors.New("the batch changed since you read it; read it again")
	ErrUnavailable = errors.New("the carrier's record cannot be read for this brand")
)

// ReportLine is one line of the carrier's daily report, in its own values.
type ReportLine struct {
	MSISDN         string `json:"msisdn"`
	ICCID          string `json:"iccid"`
	State          string `json:"state"`
	BillingCode    string `json:"billing_code"`
	BundleID       string `json:"bundle_id"`
	ActivationDate string `json:"activation_date"`
}

// Batch is one report and what became of its lines.
type Batch struct {
	ID             string     `json:"batch_id"`
	TenantID       string     `json:"-"`
	BrandID        string     `json:"brand_id"`
	SourceAccount  string     `json:"source_account"`
	ReportPath     string     `json:"report_path"`
	ReportDate     string     `json:"report_date"`
	ReportSHA256   string     `json:"report_sha256"`
	TotalLines     int        `json:"total_lines"`
	AdoptActive    int        `json:"adopt_active"`
	AdoptSuspended int        `json:"adopt_suspended"`
	AlreadyHeld    int        `json:"already_held"`
	Deactivated    int        `json:"deactivated"`
	Exceptions     int        `json:"exceptions"`
	OpenExceptions int        `json:"open_exceptions"`
	NotOnReport    int        `json:"not_on_report"`
	LinesNew       *int       `json:"lines_new"`
	LinesGone      *int       `json:"lines_gone"`
	LinesChanged   *int       `json:"lines_changed"`
	ToCheck        int        `json:"to_check"`
	Status         string     `json:"status"`
	CreatedBy      string     `json:"created_by"`
	CreatedAt      time.Time  `json:"created_at"`
	DecidedBy      string     `json:"decided_by,omitempty"`
	DecidedAt      *time.Time `json:"decided_at,omitempty"`
	DecisionNote   string     `json:"decision_note,omitempty"`
	UndoneBy       string     `json:"undone_by,omitempty"`
	UndoneAt       *time.Time `json:"undone_at,omitempty"`
	UndoNote       string     `json:"undo_note,omitempty"`
	EvidenceID     string     `json:"evidence_id,omitempty"`
	Version        int        `json:"version"`
}

// Row is one line of a batch.
type Row struct {
	ID     string `json:"row_id"`
	Number int    `json:"row_number"`
	ReportLine
	CarrierState   string     `json:"carrier_state,omitempty"`
	CarrierLast4   string     `json:"-"`
	PlanReference  string     `json:"plan_reference,omitempty"`
	CheckedAt      *time.Time `json:"checked_at,omitempty"`
	CustomerID     string     `json:"customer_id,omitempty"`
	AccountID      string     `json:"account_id,omitempty"`
	ProductID      string     `json:"product_id,omitempty"`
	SIMType        string     `json:"sim_type,omitempty"`
	Jurisdiction   string     `json:"-"`
	Region         string     `json:"-"`
	Answer         string     `json:"answer,omitempty"`
	AnsweredReason string     `json:"-"`
	AnsweredBy     string     `json:"answered_by,omitempty"`
	AnsweredAt     *time.Time `json:"answered_at,omitempty"`
	Outcome        string     `json:"outcome"`
	Reason         string     `json:"reason,omitempty"`
	// Open: an exception nobody has answered.
	Open bool `json:"open"`
	// Products are the brand's plans the carrier's plan may be.
	Products []string `json:"product_choices"`
	// Held is what ZoikoNex has for the SIM and number: "" or one of
	// HeldActive, HeldSuspended or a reason.
	Held      string `json:"-"`
	Duplicate bool   `json:"-"`
	// SIMID is the adopted line's SIM, which billing files its plan under.
	SIMID string `json:"sim_id,omitempty"`
}

var (
	sha    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	number = regexp.MustCompile(`^[0-9]{8,15}$`)
)

func Invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

func Conflict(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrConflict, fmt.Sprintf(format, args...))
}

// Fresh refuses a report too old to adopt from, or from the future.
func (b *Batch) Fresh(now time.Time) error {
	day, err := time.Parse(time.DateOnly, b.ReportDate)
	if err != nil {
		return Invalid("report_date must be YYYY-MM-DD")
	}
	switch age := now.UTC().Sub(day); {
	case age < -24*time.Hour:
		return Invalid("the report is dated in the future")
	case age >= (MaxReportAge+1)*24*time.Hour:
		return Conflict("the carrier's report of %s is more than %d days old; get the latest one first", b.ReportDate, MaxReportAge)
	}
	return nil
}

func (b *Batch) Validate(lines int) error {
	switch {
	case b.SourceAccount == "" || len(b.SourceAccount) > 100:
		return Invalid("source_account is required, up to 100 letters")
	case b.ReportPath == "" || len(b.ReportPath) > 500:
		return Invalid("the report's path is required")
	case !sha.MatchString(b.ReportSHA256):
		return Invalid("the report's sha256 must be 64 hex letters")
	case lines == 0 || lines > MaxLines:
		return Invalid("a report has 1 to %d lines", MaxLines)
	}
	return nil
}

// SameNumber compares phone numbers with or without the US country code.
func SameNumber(a, b string) bool { return NumberKey(a) == NumberKey(b) }

func NumberKey(n string) string {
	n = strings.TrimPrefix(strings.TrimSpace(n), "+")
	if len(n) == 11 && n[0] == '1' {
		return n[1:]
	}
	return n
}

// Clean trims a report line and writes its ICCID as digits.
func (l ReportLine) Clean() ReportLine {
	l.MSISDN, l.State = strings.TrimPrefix(strings.TrimSpace(l.MSISDN), "+"), strings.ToUpper(strings.TrimSpace(l.State))
	l.ICCID, l.BillingCode = strings.TrimSpace(l.ICCID), strings.TrimSpace(l.BillingCode)
	if d, ok := simimport.NormalizeICCID(l.ICCID); ok {
		l.ICCID = d
	}
	return l
}

// MarkDuplicates marks SIMs listed twice, and numbers two live lines share.
func MarkDuplicates(rows []Row) {
	sims, numbers := map[string]int{}, map[string]int{}
	for _, r := range rows {
		sims[r.ICCID]++
		if r.State != reportDeactivated {
			numbers[NumberKey(r.MSISDN)]++
		}
	}
	for i := range rows {
		r := &rows[i]
		r.Duplicate = sims[r.ICCID] > 1 || (r.State != reportDeactivated && numbers[NumberKey(r.MSISDN)] > 1)
	}
}

// Evaluate decides the line's outcome from what is known now.
func (r *Row) Evaluate() {
	r.Outcome, r.Reason = r.decide()
	r.Open = r.Outcome == Exception && (r.Answer == "" || r.AnsweredReason != r.Reason)
}

func (r *Row) decide() (outcome, reason string) {
	no := func(reason string) (string, string) { return Exception, reason }
	if _, ok := simimport.NormalizeICCID(r.ICCID); !ok {
		return no(InvalidSIM)
	}
	switch {
	case r.Duplicate:
		return no(Repeated)
	case r.Held == OtherTenant || r.Held == OtherBrand:
		return no(r.Held)
	}
	ours := r.Held == HeldActive || r.Held == HeldSuspended
	switch r.State {
	case reportDeactivated:
		if ours {
			return no(StateDiffers)
		}
		return Deactivated, ""
	case reportActive, reportSuspended:
	default:
		return no(UnknownState)
	}
	active := r.State == reportActive
	switch {
	case !number.MatchString(r.MSISDN):
		return no(InvalidNumber)
	case ours && active == (r.Held == HeldActive):
		return AlreadyHeld, ""
	case ours:
		return no(StateDiffers)
	case r.Held != "":
		return no(r.Held)
	case r.CheckedAt == nil:
		return no(NotChecked)
	case r.CarrierState == CarrierNotFound:
		return no(NotAtCarrier)
	case active && r.CarrierState != carrierActive, !active && r.CarrierState != carrierSuspended,
		!strings.HasSuffix(r.MSISDN, r.CarrierLast4) || len(r.CarrierLast4) != 4:
		return no(CarrierDiffers)
	case r.PlanReference == "" || len(r.Products) == 0:
		return no(PlanNotRegistered)
	case r.ProductID == "":
		return no(PlanNotChosen)
	case r.SIMType == "":
		return no(SIMTypeUnknown)
	case r.AccountID == "":
		return no(OwnerMissing)
	case active:
		return AdoptActive, ""
	}
	return AdoptSuspended, ""
}

// Adoptable: the line will be recorded when the batch is adopted.
func (r *Row) Adoptable() bool { return r.Outcome == AdoptActive || r.Outcome == AdoptSuspended }

// NeedsCheck: the carrier's record must be read before the line can be decided.
func (r *Row) NeedsCheck(now time.Time) bool {
	return r.Reason == NotChecked || ((r.Adoptable() || r.CheckedAt != nil && r.Outcome == Exception) && now.Sub(*r.CheckedAt) >= CheckValid)
}

// SIMStatus is the state the line's SIM is recorded in.
func (r *Row) SIMStatus() string {
	if r.Outcome == AdoptSuspended {
		return sim.StatusSuspended
	}
	return sim.StatusActivated
}

// Count sets the batch's totals from its lines.
func (b *Batch) Count(rows []Row, now time.Time) {
	b.TotalLines, b.AdoptActive, b.AdoptSuspended, b.AlreadyHeld, b.Deactivated, b.Exceptions, b.OpenExceptions, b.ToCheck = len(rows), 0, 0, 0, 0, 0, 0, 0
	for i := range rows {
		switch rows[i].Outcome {
		case AdoptActive:
			b.AdoptActive++
		case AdoptSuspended:
			b.AdoptSuspended++
		case AlreadyHeld:
			b.AlreadyHeld++
		case Deactivated:
			b.Deactivated++
		default:
			b.Exceptions++
		}
		if rows[i].Open {
			b.OpenExceptions++
		}
		if rows[i].NeedsCheck(now) {
			b.ToCheck++
		}
	}
}

// Compare counts what changed since the earlier report.
func (b *Batch) Compare(before, now []Row) {
	was := make(map[string]Row, len(before))
	for _, r := range before {
		was[r.ICCID] = r
	}
	fresh, changed := 0, 0
	for _, r := range now {
		old, ok := was[r.ICCID]
		switch {
		case !ok:
			fresh++
		case old.State != r.State || old.MSISDN != r.MSISDN || old.BillingCode != r.BillingCode:
			changed++
		}
		delete(was, r.ICCID)
	}
	gone := len(was)
	b.LinesNew, b.LinesGone, b.LinesChanged = &fresh, &gone, &changed
}

// CarryOver keeps what staff said about the same SIM and number.
func (r *Row) CarryOver(old Row) {
	if old.MSISDN != r.MSISDN {
		return
	}
	r.CustomerID, r.AccountID, r.ProductID, r.Jurisdiction, r.Region = old.CustomerID, old.AccountID, old.ProductID, old.Jurisdiction, old.Region
	r.Answer, r.AnsweredReason, r.AnsweredBy, r.AnsweredAt = old.Answer, old.AnsweredReason, old.AnsweredBy, old.AnsweredAt
	if old.SIMType != "" {
		r.SIMType = old.SIMType
	}
}

type Repository interface {
	Create(ctx context.Context, b *Batch, rows []Row) error
	// Get returns nil, nil when the brand has no such batch.
	Get(ctx context.Context, tenantID, brandID, id string, lock bool) (*Batch, error)
	// Latest is the brand's newest batch, or nil.
	Latest(ctx context.Context, tenantID, brandID string, lock bool) (*Batch, error)
	List(ctx context.Context, tenantID, brandID string, limit int) ([]Batch, error)
	// Rows returns every line with what ZoikoNex holds for it now.
	Rows(ctx context.Context, b *Batch) ([]Row, error)
	// Save writes the batch if its version still matches, and the given rows.
	Save(ctx context.Context, b *Batch, rows []Row, actor string) error
	// SIMTypes tells SIM types the carrier's SIM files gave, by ICCID.
	SIMTypes(ctx context.Context, tenantID, brandID string, iccids []string) (map[string]string, error)
	// Products are the brand's plans by what the carrier's plan is called.
	Products(ctx context.Context, tenantID, brandID string) (map[string][]string, error)
	NotOnReport(ctx context.Context, b *Batch) (int, error)
	// Adopt writes the line's SIM and its adopted line, and sets r.SIMID.
	Adopt(ctx context.Context, b *Batch, r *Row, actor string) error
	// ChangedSince counts the batch's lines that had a change asked for.
	ChangedSince(ctx context.Context, b *Batch) (int, error)
	// Undo takes the batch's lines back out.
	Undo(ctx context.Context, b *Batch, actor string) error
}
