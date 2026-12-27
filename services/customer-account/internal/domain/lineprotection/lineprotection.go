// Package lineprotection holds each US wireless line's FCC protections
// (D08, backend #196): the customer's port-out lock and SIM-change lock, two
// independent controls, and the transfer PIN used to validate port-outs
// (stored only as a hash). It decides the three kinds of protected request:
//
//   - Port-out validation: when another carrier asks for one of our numbers,
//     the MVNO-C host asks ZoikoNex and expects a response code. Only 7A
//     releases the number. A number ZoikoNex does not hold, or a line with no
//     transfer PIN yet, is held with 6H (the gaining carrier retries) and opened
//     for an agent, so a customer is neither released unchecked nor wrongly
//     refused.
//   - SIM-change check: before ZoikoNex sends a SIM change to a carrier. A
//     locked line is refused; a line ZoikoNex does not hold cannot be shown to
//     be unlocked, so it is refused too and opened for an agent.
//   - Line cancellation check: before ZoikoNex cancels a line at a carrier. Only
//     the account lock of a line separation request refuses it; the customer's
//     two locks are about other changes.
package lineprotection

import (
	"errors"
	"strings"
	"time"
	"unicode"
)

// Response codes (MVNO-C async spec, Appendix A, port-out validation).
const (
	CodeApproved      = "7A" // MDN_OK
	CodeHold          = "6H" // SYSTEM_OUTAGES: a delay, the gaining carrier retries
	CodeNotActive     = "6D" // MDN_NOT_ACTIVE
	CodePortProtected = "6P" // MDN_HAS_SRV_PROV_PORT_PROTECT
	CodeAccountNumber = "8A" // ACCOUNT_NUM_REQ_OR_INCORRECT
	CodePIN           = "8C" // PASS_PIN_REQ_OR_INCORRECT
	CodeZIP           = "8D" // ZIP_CODE_REQ_OR_INCORRECT
)

// Answers to a SIM-change or line cancellation check.
const (
	AnswerAllowed = "ALLOWED"
	AnswerDenied  = "DENIED"
)

// Request types recorded.
const (
	TypePortOut      = "PORT_OUT"
	TypeSIMChange    = "SIM_CHANGE"
	TypeCancellation = "LINE_CANCELLATION"
)

// Reasons recorded with each answer.
const (
	ReasonApproved        = "APPROVED"
	ReasonUnknownNumber   = "UNKNOWN_NUMBER"
	ReasonNoPIN           = "NO_PIN_SET"
	ReasonTooManyFailures = "TOO_MANY_FAILED_ATTEMPTS"
	ReasonAccountClosed   = "ACCOUNT_CLOSED"
	ReasonLocked          = "PORT_OUT_LOCKED"
	ReasonSIMLocked       = "SIM_CHANGE_LOCKED"
	// ReasonAccountLocked: every line on the account is locked for now. It is
	// deliberately neutral: it is recorded, published and seen by agents, who
	// must not learn of a line separation request from it (64.6402(h), (i)).
	ReasonAccountLocked   = "ACCOUNT_LOCKED"
	ReasonNotRegistered   = "LINE_NOT_REGISTERED"
	ReasonAccountMismatch = "ACCOUNT_NUMBER_MISMATCH"
	ReasonPINMismatch     = "PIN_MISMATCH"
	ReasonZIPMismatch     = "ZIP_MISMATCH"
	// ReasonProtectionChanged: between the check and the send, the
	// line's protection was replaced (closed and registered again).
	ReasonProtectionChanged = "PROTECTION_CHANGED"
)

// Review states of a validation. A held validation is OPEN until an agent
// resolves it; every other answer needs no review.
const (
	ReviewNone     = "NONE"
	ReviewOpen     = "OPEN"
	ReviewResolved = "RESOLVED"
)

// MaxFailedAttempts is how many refused credential checks a line takes within
// FailureWindow before further requests are held for an agent instead of
// answered: the PIN must not be guessable by repeated asking.
const (
	MaxFailedAttempts = 5
	FailureWindow     = 24 * time.Hour
)

var (
	ErrInvalidMSISDN = errors.New("msisdn must be a 10-digit US number (a leading 1 is accepted)")
	ErrInvalidPIN    = errors.New("pin must be 4 to 15 digits and not one digit repeated")
	ErrInvalidReason = errors.New("reason is required to change a port-out lock")
	ErrNotFound      = errors.New("port-out protection not found")
	// ErrNoAlertContact: the line's customer has no verified email to alert.
	ErrNoAlertContact  = errors.New("the customer holding this line has no verified email")
	ErrLineTaken       = errors.New("this number already has an active port-out protection")
	ErrAccountNotFound = errors.New("account not found")
	ErrNotOpen         = errors.New("only an open (held) validation can be resolved")
	ErrNotConfirmable  = errors.New("only an allowed check of the same kind can be confirmed")
	ErrVersionConflict = errors.New("the protection was changed by someone else; read it again")
	ErrNoteRequired    = errors.New("a resolution note is required")
	ErrInvalidPeriod   = errors.New("the period's end must be after its start")
	ErrInvalidType     = errors.New("type must be SIM_CHANGE or PORT_OUT")
	ErrInvalidMeasure  = errors.New("a measure needs a name, a description, applies_to (SIM_CHANGE, PORT_OUT or BOTH) and deployed_at")
	ErrAlreadyRetired  = errors.New("the measure is already retired")
	ErrRetiredBefore   = errors.New("retired_at cannot be before deployed_at")
	ErrHoldExists      = errors.New("the line already has an active alert hold")
	ErrHoldReleased    = errors.New("the alert hold is already released")
	ErrInvalidCaseRef  = errors.New("case_ref must be 1 to 64 letters, digits, '-' or '_' (a reference, never personal data)")
)

// NormalizeMSISDN reduces a US number to its 10 digits.
func NormalizeMSISDN(raw string) (string, error) {
	var b strings.Builder
	for _, r := range raw {
		if unicode.IsDigit(r) {
			b.WriteRune(r)
		} else if !strings.ContainsRune(" +-().", r) {
			return "", ErrInvalidMSISDN
		}
	}
	d := b.String()
	if len(d) == 11 && d[0] == '1' {
		d = d[1:]
	}
	if len(d) != 10 {
		return "", ErrInvalidMSISDN
	}
	return d, nil
}

// ValidatePIN checks a transfer PIN before it is hashed.
func ValidatePIN(pin string) error {
	if len(pin) < 4 || len(pin) > 15 {
		return ErrInvalidPIN
	}
	for _, r := range pin {
		if r < '0' || r > '9' {
			return ErrInvalidPIN
		}
	}
	if strings.Count(pin, pin[:1]) == len(pin) {
		return ErrInvalidPIN
	}
	return nil
}

// Protection is one line's port-out protection.
type Protection struct {
	ProtectionID      string
	TenantID          string
	BrandID           string
	AccountID         string
	MSISDN            string
	PINHash           string
	PINSetAt          *time.Time
	PortOutLocked     bool
	PortLockChangedAt *time.Time
	PortLockChangedBy string
	PortLockReason    string
	SIMChangeLocked   bool
	SIMLockChangedAt  *time.Time
	SIMLockChangedBy  string
	SIMLockReason     string
	Status            string
	Version           int
	CreatedAt         time.Time
	UpdatedAt         time.Time
	CreatedBy         string
	UpdatedBy         string
	CorrelationID     string
}

// Line is what a validation is decided against: the protection plus the facts
// of the account that owns it.
type Line struct {
	Protection    Protection
	AccountNumber string
	AccountStatus string
	PostalCode    string // the account holder's billing (else primary) postal code; may be empty
	Separation    Separation
}

// Separation is what an open, complete line separation request means for a
// line. AccountLocked: the request affects the line's account, so no SIM change,
// port-out or cancellation goes through (47 CFR 64.6402(k)). The Requested
// fields: that change is part of the separation of a verified
// survivor, so it goes through whatever lock is on (64.6402(l)). They lift
// locks only: the account number, PIN and ZIP are still checked.
type Separation struct {
	AccountLocked         bool
	SIMChangeRequested    bool
	PortOutRequested      bool
	CancellationRequested bool
}

// lockReason is why a lock refuses a change, or "" when none does.
func lockReason(ownLock bool, ownReason string, accountLocked, partOfSeparation bool) string {
	switch {
	case partOfSeparation:
		return ""
	case ownLock:
		return ownReason
	case accountLocked:
		return ReasonAccountLocked
	}
	return ""
}

// PortOutRequest is a port-out validation as the host asks it. PIN and AccountNumber
// are customer secrets: compared, never stored or logged.
type PortOutRequest struct {
	TenantID      string
	ConnectorID   string
	MSISDN        string
	AccountNumber string
	PIN           string
	ZIP           string
	Name          string
}

// Decision is the answer and why.
type Decision struct {
	Code   string
	Reason string
	Review string
	// RequestID is the recorded request the decision answers.
	RequestID string
}

// PINMatcher compares a PIN with its stored hash.
type PINMatcher func(hash, pin string) bool

// DecidePortOut answers a validation. line is nil when ZoikoNex holds no active
// protection for the number. recentFailures counts refused credential checks
// for the number within FailureWindow.
//
// Order matters: a lock wins over correct credentials (a PIN never overrides a
// lock), and the failure limit is checked before the PIN is compared.
func DecidePortOut(req PortOutRequest, line *Line, recentFailures int, match PINMatcher) Decision {
	hold := func(reason string) Decision { return Decision{Code: CodeHold, Reason: reason, Review: ReviewOpen} }
	refuse := func(code, reason string) Decision { return Decision{Code: code, Reason: reason, Review: ReviewNone} }

	if line == nil {
		return hold(ReasonUnknownNumber)
	}
	if line.AccountStatus == "CLOSED" {
		return refuse(CodeNotActive, ReasonAccountClosed)
	}
	if reason := lockReason(line.Protection.PortOutLocked, ReasonLocked, line.Separation.AccountLocked, line.Separation.PortOutRequested); reason != "" {
		return refuse(CodePortProtected, reason)
	}
	if recentFailures >= MaxFailedAttempts {
		return hold(ReasonTooManyFailures)
	}
	if line.Protection.PINHash == "" {
		return hold(ReasonNoPIN)
	}
	if !strings.EqualFold(strings.TrimSpace(req.AccountNumber), strings.TrimSpace(line.AccountNumber)) {
		return refuse(CodeAccountNumber, ReasonAccountMismatch)
	}
	if strings.TrimSpace(req.PIN) == "" || !match(line.Protection.PINHash, strings.TrimSpace(req.PIN)) {
		return refuse(CodePIN, ReasonPINMismatch)
	}
	if want := zip5(line.PostalCode); want != "" && zip5(req.ZIP) != want {
		return refuse(CodeZIP, ReasonZIPMismatch)
	}
	return Decision{Code: CodeApproved, Reason: ReasonApproved, Review: ReviewNone}
}

// CredentialFailureReasons are the refusals that count toward the failure limit.
var CredentialFailureReasons = []string{ReasonAccountMismatch, ReasonPINMismatch, ReasonZIPMismatch}

// IsCredentialFailure reports whether a reason counts toward the failure limit.
func IsCredentialFailure(reason string) bool {
	for _, r := range CredentialFailureReasons {
		if r == reason {
			return true
		}
	}
	return false
}

// zip5 is the five-digit US ZIP of a postal code ("94105-1234" -> "94105"),
// or "" when it has none.
func zip5(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
			if b.Len() == 5 {
				return b.String()
			}
		} else if b.Len() > 0 {
			break
		}
	}
	return ""
}

// RequestRecord is one recorded protected request and its answer.
type RequestRecord struct {
	RequestID      string
	RequestType    string
	TenantID       string
	BrandID        string
	ProtectionID   string
	MSISDN         string
	ConnectorID    string
	AnsweredCode   string
	Reason         string
	ReviewStatus   string
	ResolvedAt     *time.Time
	ResolvedBy     string
	ResolutionNote string
	CreatedAt      time.Time
	CorrelationID  string
	// The recheck right before the carrier call (D08 A4): the
	// latest one, if any.
	ConfirmedAt   *time.Time
	ConfirmCode   string
	ConfirmReason string
}

// Confirm is the recheck of an allowed request right before it is sent: a lock
// may have been turned on, or the line re-registered, since the check. d is the
// same rule's decision for the line now.
func Confirm(req *RequestRecord, line *Line, d Decision) Decision {
	protectionID := ""
	if line != nil {
		protectionID = line.Protection.ProtectionID
	}
	if d.Code == AnswerAllowed && protectionID != req.ProtectionID {
		d = Decision{Code: AnswerDenied, Reason: ReasonProtectionChanged, Review: ReviewNone}
	}
	d.RequestID = req.RequestID
	return d
}

// DecideSIMChange answers whether a SIM change may be sent to the carrier for
// a line. line is nil when ZoikoNex holds no active protection for the number:
// then the lock state cannot be shown, so the change is refused and held for
// an agent rather than allowed.
func DecideSIMChange(line *Line) Decision {
	switch {
	case line == nil:
		return Decision{Code: AnswerDenied, Reason: ReasonNotRegistered, Review: ReviewOpen}
	case line.AccountStatus == "CLOSED":
		return Decision{Code: AnswerDenied, Reason: ReasonAccountClosed, Review: ReviewNone}
	}
	if reason := lockReason(line.Protection.SIMChangeLocked, ReasonSIMLocked, line.Separation.AccountLocked, line.Separation.SIMChangeRequested); reason != "" {
		return Decision{Code: AnswerDenied, Reason: reason, Review: ReviewNone}
	}
	return Decision{Code: AnswerAllowed, Reason: ReasonApproved, Review: ReviewNone}
}

// DecideCancellation answers whether a line may be cancelled at the carrier.
// Only the account lock refuses it, so a closed account's lines can still be
// cancelled. line is nil when ZoikoNex holds no active protection for the
// number: its account is then unknown, so while any account of the tenant is
// locked (anyLocked) it cannot be shown to be unaffected and is held for an
// agent; with no account locked there is no lock it could be under.
func DecideCancellation(line *Line, anyLocked bool) Decision {
	if line == nil {
		if anyLocked {
			return Decision{Code: AnswerDenied, Reason: ReasonNotRegistered, Review: ReviewOpen}
		}
		return Decision{Code: AnswerAllowed, Reason: ReasonApproved, Review: ReviewNone}
	}
	if reason := lockReason(false, "", line.Separation.AccountLocked, line.Separation.CancellationRequested); reason != "" {
		return Decision{Code: AnswerDenied, Reason: reason, Review: ReviewNone}
	}
	return Decision{Code: AnswerAllowed, Reason: ReasonApproved, Review: ReviewNone}
}

// MaskMSISDN shows only the last four digits.
func MaskMSISDN(msisdn string) string {
	if len(msisdn) <= 4 {
		return msisdn
	}
	return strings.Repeat("*", len(msisdn)-4) + msisdn[len(msisdn)-4:]
}

// RequestSummary counts the protected requests of one type recorded in a
// period, by answer and by reason. RequestIDs lists every request counted, so
// a report can show its sources.
type RequestSummary struct {
	RequestType string         `json:"request_type"`
	Received    int            `json:"received"`
	ByCode      map[string]int `json:"by_code"`
	ByReason    map[string]int `json:"by_reason"`
	RequestIDs  []string       `json:"request_ids"`
}

// ValidRequestType reports whether t is a request type the FCC records count
// (47 CFR 64.2010(h)(8)). Line cancellations are not part of them.
func ValidRequestType(t string) bool { return t == TypeSIMChange || t == TypePortOut }

// Measure is one SIM-change or port-out protection measure a provider has
// deployed, with the dates it took effect and was retired.
type Measure struct {
	MeasureID        string     `json:"measure_id"`
	TenantID         string     `json:"-"`
	BrandID          string     `json:"brand_id,omitempty"`
	Name             string     `json:"name"`
	Description      string     `json:"description"`
	AppliesTo        string     `json:"applies_to"`
	DeployedAt       time.Time  `json:"deployed_at"`
	RetiredAt        *time.Time `json:"retired_at"`
	RetirementReason string     `json:"retirement_reason,omitempty"`
	Status           string     `json:"status"`
	Version          int        `json:"version"`
	CreatedAt        time.Time  `json:"created_at"`
	CreatedBy        string     `json:"created_by"`
	UpdatedBy        string     `json:"updated_by,omitempty"`
}

// Validate checks a measure before it is recorded.
func (m *Measure) Validate() error {
	m.Name, m.Description = strings.TrimSpace(m.Name), strings.TrimSpace(m.Description)
	if m.Name == "" || m.Description == "" || m.DeployedAt.IsZero() ||
		(m.AppliesTo != TypeSIMChange && m.AppliesTo != TypePortOut && m.AppliesTo != "BOTH") {
		return ErrInvalidMeasure
	}
	return nil
}

// Retire ends a measure at a time, with a reason.
func (m *Measure) Retire(at time.Time, reason, by string) error {
	if m.RetiredAt != nil {
		return ErrAlreadyRetired
	}
	if strings.TrimSpace(reason) == "" {
		return ErrInvalidReason
	}
	if at.Before(m.DeployedAt) {
		return ErrRetiredBefore
	}
	m.RetiredAt, m.RetirementReason, m.Status, m.UpdatedBy = &at, strings.TrimSpace(reason), "RETIRED", by
	return nil
}

// Safe Connections (47 CFR Part 64 Subpart II). While a line has an active
// alert hold, no ordinary SIM-change or port-out alert is sent about it, so a
// line separation is never announced to an alleged abuser.
const (
	HoldReasonSafeConnections = "SAFE_CONNECTIONS"
	HoldActive                = "ACTIVE"
	HoldReleased              = "RELEASED"
)

// AlertHold withholds ordinary request alerts on one protected line. It holds
// no case detail: CaseRef is an opaque reference to the restricted case.
type AlertHold struct {
	HoldID       string     `json:"hold_id"`
	TenantID     string     `json:"-"`
	BrandID      string     `json:"brand_id,omitempty"`
	ProtectionID string     `json:"protection_id"`
	ReasonCode   string     `json:"reason_code"`
	CaseRef      string     `json:"case_ref,omitempty"`
	PlacedAt     time.Time  `json:"placed_at"`
	PlacedBy     string     `json:"placed_by"`
	ReleasedAt   *time.Time `json:"released_at"`
	ReleasedBy   string     `json:"released_by,omitempty"`
	ReleaseNote  string     `json:"release_note,omitempty"`
	Status       string     `json:"status"`
	Version      int        `json:"version"`
}

// ValidCaseRef reports whether ref is empty or a plain reference.
func ValidCaseRef(ref string) bool {
	if len(ref) > 64 {
		return false
	}
	for _, r := range ref {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// Release ends the hold, with a note.
func (h *AlertHold) Release(at time.Time, note, by string) error {
	if h.Status != HoldActive {
		return ErrHoldReleased
	}
	if strings.TrimSpace(note) == "" {
		return ErrNoteRequired
	}
	if at.Before(h.PlacedAt) {
		at = h.PlacedAt
	}
	h.ReleasedAt, h.ReleasedBy, h.ReleaseNote, h.Status = &at, by, strings.TrimSpace(note), HoldReleased
	return nil
}
