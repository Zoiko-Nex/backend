// Package safeconnections is the line separation case record (Safe Connections
// Act, 47 CFR Part 64 Subpart II; directive ZN-PC-004-F).
//
// The record holds no raw personal data (ZN-ADR-013): no names, no contact
// details, no documents. It records which lines the request names and in what
// role, whether each element of a complete request (64.6401(a)) was provided,
// the chosen contact method and language, the authentication result
// (64.6402(b)), the deadlines (64.6402(a), (d), (e)), the notices sent and the
// outcome. Submitted detail is disposed of 90 days after receipt
// (64.6401(d)), or later when a law enforcement request allows it
// (64.6401(d)(2)); the verification record stays (64.6401(d)(3)).
package safeconnections

import (
	"context"
	"errors"
	"strings"
	"time"
	_ "time/tzdata" // the deadline zone must load in a minimal container
)

// Case status. RECEIVED until every element of a complete request is there,
// then COMPLETE; a closed case is SEPARATED, NOT_FEASIBLE, REJECTED or WITHDRAWN.
const (
	StatusReceived    = "RECEIVED"
	StatusComplete    = "COMPLETE"
	StatusSeparated   = "SEPARATED"
	StatusNotFeasible = "NOT_FEASIBLE"
	StatusRejected    = "REJECTED"
	StatusWithdrawn   = "WITHDRAWN"
)

// Line roles in a request (64.6401(a)(3)-(5)).
const (
	RoleSurvivor = "SURVIVOR" // used by the survivor
	RoleInCare   = "IN_CARE"  // used by a person in the survivor's care
	RoleAbuser   = "ABUSER"   // used by the abuser
)

// Evidence of a covered act (64.6401(a)(9)): the kind received, never the
// document.
var EvidenceTypes = map[string]bool{
	"PROFESSIONAL_AFFIDAVIT":    true, // medical, mental health, social worker, victim services, court employee
	"POLICE_REPORT":             true,
	"STATEMENT_TO_COURT":        true, // police statement to a magistrate or judge
	"CHARGING_DOCUMENT":         true,
	"PROTECTIVE_ORDER":          true, // protective or restraining order
	"MILITARY_PROTECTIVE_ORDER": true,
	"OTHER_OFFICIAL_RECORD":     true,
}

// Contact methods the survivor may choose (64.6402(c)(3)).
var ContactMethods = map[string]bool{"PHONE_CALL": true, "SMS": true, "EMAIL": true, "MAIL": true, "IN_PERSON": true}

// Authentication of the survivor (64.6402(b)).
const (
	AuthPending  = "PENDING"
	AuthVerified = "VERIFIED"
	AuthFailed   = "FAILED"
)

var AuthMethods = map[string]bool{
	"ACCOUNT_HOLDER_STANDARD": true, // the provider's standard for account holders and designated users (b)(1)
	"LINE_USER_CHECK":         true, // methods reasonably designed to confirm the survivor uses the line (b)(2)
}

// Close reasons.
var CloseReasons = map[string]map[string]bool{
	StatusNotFeasible: {"TECHNICAL": true, "OPERATIONAL": true},
	StatusRejected:    {"INCOMPLETE": true, "SUSPECTED_FRAUD": true, "AUTHENTICATION_FAILED": true},
}

// Notices recorded on a case.
const (
	NoticeSubmission = "SUBMISSION"         // 64.6402(c)(1): we may contact you to confirm, or if we cannot separate
	NoticeOutcome    = "OUTCOME"            // separated, not feasible (d) or rejected (e)
	NoticeFormalDate = "FORMAL_NOTICE_DATE" // 64.6402(g): the date of formal notice to the account holder
)

// DisposalAfter is how long submitted detail may be kept (64.6401(d)).
const DisposalAfter = 90 * 24 * time.Hour

// DeadlineWarning is how long before due_at an open case is raised as at risk:
// half of the shortest time the rule allows.
const DeadlineWarning = 24 * time.Hour

// DeadlineZone and close of business set the two-business-day deadline. The
// company has not named its zone or its holidays: until it does, the earliest
// US close of business is used and no holiday is skipped, so the deadline is
// never later than the rule allows.
const (
	DeadlineZone    = "America/New_York"
	CloseOfBusiness = 17
)

var (
	ErrInvalidCase       = errors.New("a case needs at least one line, each with a US number and a role (SURVIVOR, IN_CARE or ABUSER)")
	ErrInvalidField      = errors.New("unknown evidence_type, contact_method, contact_language, auth_status or auth_method")
	ErrInvalidLineChange = errors.New("a SIM change, port-out or cancellation can be part of the separation only for a line named in the case as SURVIVOR or IN_CARE")
	ErrClosed            = errors.New("the case is closed")
	ErrCannotClose       = errors.New("the case cannot be closed this way")
	ErrNotFound          = errors.New("Safe Connections case not found")
	ErrVersionConflict   = errors.New("the case was changed by someone else; read it again")
	ErrInvalidNotice     = errors.New("notice kind must be SUBMISSION, OUTCOME or FORMAL_NOTICE_DATE")
	ErrInvalidReceivedAt = errors.New("received_at cannot be in the future")
	ErrInvalidRetention  = errors.New("keeping a record needs request_ref (1 to 64 letters, digits, '-' or '_', never personal data) and a retain_until after the 90-day disposal date and in the future")
	ErrNotRetained       = errors.New("the record is not being kept beyond 90 days")
)

// Line is one number the request names.
type Line struct {
	MSISDN       string `json:"msisdn"`
	Role         string `json:"role"`
	ProtectionID string `json:"protection_id,omitempty"` // the protected line, when registered
	// The changes this line needs as part of the separation. Once the survivor
	// is verified they go through whatever lock is on (64.6402(l)).
	SIMChangeRequested    bool `json:"sim_change_requested"`
	PortOutRequested      bool `json:"port_out_requested"`
	CancellationRequested bool `json:"cancellation_requested"`
}

// needsChange reports whether any change is marked on the line.
func (l Line) needsChange() bool {
	return l.SIMChangeRequested || l.PortOutRequested || l.CancellationRequested
}

// Checklist is what a complete request must contain (64.6401(a)): whether
// each element was provided, never the element itself.
type Checklist struct {
	ReliefRequested            bool   `json:"relief_requested"` // (a)(1)
	NamesProvided              bool   `json:"names_provided"`   // (a)(6)
	ContactMethod              string `json:"contact_method"`   // (a)(7)
	ContactLanguage            string `json:"contact_language"` // 64.6402(c)(4)
	Represented                bool   `json:"represented"`      // (a)(8)
	RepresentativeInfoProvided bool   `json:"representative_info_provided"`
	InCareAffidavit            bool   `json:"in_care_affidavit"` // (a)(4)
	EvidenceType               string `json:"evidence_type"`     // (a)(9)
}

// Case is one line separation request.
type Case struct {
	CaseID              string     `json:"case_id"`
	TenantID            string     `json:"-"`
	AccountID           string     `json:"account_id,omitempty"`
	Status              string     `json:"status"`
	Lines               []Line     `json:"lines"`
	Checklist           Checklist  `json:"checklist"`
	Missing             []string   `json:"missing"`
	Overdue             bool       `json:"overdue"`        // open past due_at (computed, not stored)
	AtRisk              bool       `json:"at_risk"`        // open and due within DeadlineWarning, or overdue (computed)
	AccountLocked       bool       `json:"account_locked"` // SIM changes, port-outs and cancellations on the account are refused (computed)
	AuthStatus          string     `json:"auth_status"`
	AuthMethod          string     `json:"auth_method,omitempty"`
	ReceivedAt          time.Time  `json:"received_at"`
	CompletedAt         *time.Time `json:"completed_at"`
	DueAt               time.Time  `json:"due_at"`
	SubmissionNoticeAt  *time.Time `json:"submission_notice_at"`
	OutcomeNoticeAt     *time.Time `json:"outcome_notice_at"`
	FormalNoticeDateAt  *time.Time `json:"formal_notice_date_at"`
	ClosedAt            *time.Time `json:"closed_at"`
	CloseReason         string     `json:"close_reason,omitempty"`
	AlternativesOffered bool       `json:"alternatives_offered"`
	DisposeAfter        time.Time  `json:"dispose_after"`
	DisposedAt          *time.Time `json:"disposed_at"`
	// Kept beyond DisposeAfter for a law enforcement request (64.6401(d)(2)).
	RetainUntil  *time.Time `json:"retain_until"`
	RetentionRef string     `json:"retention_ref,omitempty"`
	HandledBy    string     `json:"handled_by"`
	Version      int        `json:"version"`
}

// Open reports whether the case still needs work.
func (c *Case) Open() bool { return c.Status == StatusReceived || c.Status == StatusComplete }

// LocksAccount reports whether the case locks the affected account against SIM
// changes, port-outs and line cancellations (64.6402(k)): from a complete request until it is
// processed or denied. A disposed case locks nothing, since it can no longer be
// closed. The repository applies the same rule in SQL when a line is read.
func (c *Case) LocksAccount() bool { return c.Status == StatusComplete && c.DisposedAt == nil }

// LineChange says which changes a named line needs as part of the separation.
type LineChange struct {
	MSISDN       string `json:"msisdn"`
	SIMChange    bool   `json:"sim_change_requested"`
	PortOut      bool   `json:"port_out_requested"`
	Cancellation bool   `json:"cancellation_requested"`
}

// SetLineChanges records them. Every line must be named in the case.
func (c *Case) SetLineChanges(changes []LineChange, normalize func(string) (string, error)) error {
	for _, ch := range changes {
		n, err := normalize(ch.MSISDN)
		if err != nil {
			return ErrInvalidLineChange
		}
		found := false
		for i := range c.Lines {
			if c.Lines[i].MSISDN == n {
				l := &c.Lines[i]
				l.SIMChangeRequested, l.PortOutRequested, l.CancellationRequested = ch.SIMChange, ch.PortOut, ch.Cancellation
				found = true
			}
		}
		if !found {
			return ErrInvalidLineChange
		}
	}
	return nil
}

// Validate checks the lines and the enumerated fields.
func (c *Case) Validate(normalize func(string) (string, error)) error {
	if len(c.Lines) == 0 || len(c.Lines) > 20 {
		return ErrInvalidCase
	}
	seen := map[string]bool{}
	for i := range c.Lines {
		n, err := normalize(c.Lines[i].MSISDN)
		r := c.Lines[i].Role
		if err != nil || seen[n] || (r != RoleSurvivor && r != RoleInCare && r != RoleAbuser) {
			return ErrInvalidCase
		}
		if r == RoleAbuser && c.Lines[i].needsChange() {
			return ErrInvalidLineChange
		}
		seen[n], c.Lines[i].MSISDN = true, n
	}
	k := &c.Checklist
	k.ContactLanguage = strings.TrimSpace(k.ContactLanguage)
	if (k.EvidenceType != "" && !EvidenceTypes[k.EvidenceType]) || (k.ContactMethod != "" && !ContactMethods[k.ContactMethod]) ||
		!validLanguage(k.ContactLanguage) || (c.AuthStatus != AuthPending && c.AuthStatus != AuthVerified && c.AuthStatus != AuthFailed) ||
		(c.AuthMethod != "" && !AuthMethods[c.AuthMethod]) || (c.AuthStatus != AuthPending && c.AuthMethod == "") {
		return ErrInvalidField
	}
	return nil
}

// validLanguage accepts an empty value or a language tag such as en or es-US.
func validLanguage(s string) bool {
	if len(s) > 35 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-') {
			return false
		}
	}
	return true
}

// MissingElements lists what a complete request still lacks (64.6401(a)).
func (c *Case) MissingElements() []string {
	k, m := c.Checklist, []string{}
	add := func(cond bool, what string) {
		if !cond {
			m = append(m, what)
		}
	}
	survivorLine, inCare := false, false
	for _, l := range c.Lines {
		survivorLine = survivorLine || l.Role == RoleSurvivor || l.Role == RoleInCare
		inCare = inCare || l.Role == RoleInCare
	}
	add(k.ReliefRequested, "relief_requested")
	add(survivorLine, "a line used by the survivor or a person in their care")
	add(!inCare || k.InCareAffidavit, "in_care_affidavit")
	add(k.NamesProvided, "names_provided")
	add(k.ContactMethod != "", "contact_method")
	add(!k.Represented || k.RepresentativeInfoProvided, "representative_info_provided")
	add(k.EvidenceType != "", "evidence_type")
	return m
}

// Refresh recomputes what is missing, and moves a RECEIVED case to COMPLETE,
// with its deadline, once nothing is.
func (c *Case) Refresh(now time.Time) {
	c.Missing = c.MissingElements()
	if c.Status == StatusReceived && len(c.Missing) == 0 {
		c.Status, c.CompletedAt, c.DueAt = StatusComplete, &now, Deadline(now)
	}
}

// Close ends the case. A separation needs a complete request and a verified
// survivor; not feasible and rejected need a reason and the alternatives
// offered (64.6402(d), (e)).
func (c *Case) Close(outcome, reason string, alternativesOffered bool, at time.Time) error {
	if !c.Open() {
		return ErrClosed
	}
	switch outcome {
	case StatusSeparated:
		if c.Status != StatusComplete || c.AuthStatus != AuthVerified {
			return ErrCannotClose
		}
		reason = ""
	case StatusNotFeasible, StatusRejected:
		if !CloseReasons[outcome][reason] || !alternativesOffered {
			return ErrCannotClose
		}
	case StatusWithdrawn:
		reason = ""
	default:
		return ErrCannotClose
	}
	c.Status, c.CloseReason, c.AlternativesOffered, c.ClosedAt = outcome, reason, alternativesOffered, &at
	return nil
}

// Retain keeps the submitted detail until a date because of a law enforcement
// request, known by an opaque reference. Calling it again changes the date.
func (c *Case) Retain(ref string, until, now time.Time, validRef func(string) bool) error {
	if ref == "" || !validRef(ref) || !until.After(c.DisposeAfter) || !until.After(now) {
		return ErrInvalidRetention
	}
	c.RetentionRef, c.RetainUntil = ref, &until
	return nil
}

// EndRetention returns the case to the ordinary 90-day disposal.
func (c *Case) EndRetention() error {
	if c.RetainUntil == nil {
		return ErrNotRetained
	}
	c.RetentionRef, c.RetainUntil = "", nil
	return nil
}

// Deadline is close of business on the second business day after t: the
// day of receipt is not counted, weekends are skipped.
func Deadline(t time.Time) time.Time {
	loc, err := time.LoadLocation(DeadlineZone)
	if err != nil {
		panic("safeconnections: " + err.Error()) // tzdata is embedded
	}
	d := t.In(loc)
	day := time.Date(d.Year(), d.Month(), d.Day(), CloseOfBusiness, 0, 0, 0, loc)
	for n := 0; n < 2; {
		day = day.AddDate(0, 0, 1)
		if wd := day.Weekday(); wd != time.Saturday && wd != time.Sunday {
			n++
		}
	}
	return day.UTC()
}

// Repository stores cases. Every method is tenant-scoped.
type Repository interface {
	Create(ctx context.Context, c *Case) error
	Get(ctx context.Context, tenantID, caseID string) (*Case, error)
	// ListOpen lists open cases, the nearest deadline first.
	ListOpen(ctx context.Context, tenantID string, limit int) ([]Case, error)
	// ListClosed lists closed cases whose detail is not yet disposed of, the
	// most recently closed first.
	ListClosed(ctx context.Context, tenantID string, limit int) ([]Case, error)
	// Update writes the case when the stored version still equals c.Version.
	Update(ctx context.Context, c *Case) error
	// ListAtRisk returns open cases of every tenant due before a time, the
	// nearest deadline first, without their lines.
	ListAtRisk(ctx context.Context, before time.Time, limit int) ([]Case, error)
	// DisposeDue clears the submitted detail of up to limit cases whose
	// dispose_after, and retain_until if set, has passed, keeping the verification record, and returns
	// them (id and tenant).
	DisposeDue(ctx context.Context, now time.Time, limit int) ([]Case, error)
	SetEvidenceID(ctx context.Context, tenantID, caseID, evidenceID string) error
}
