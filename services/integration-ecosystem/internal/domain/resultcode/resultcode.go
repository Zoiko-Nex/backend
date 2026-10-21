// Package resultcode is the provider result-code registry (ZN-INT-IDD-001 §8)
// and the rules that turn a provider's answer into a platform outcome.
//
// The split matters. Which class a provider code belongs to is data — imported
// from the provider's own documents and correctable without a deploy. How each
// class is treated (may it be retried, is a write's effect known) is behaviour,
// and lives here in code where it is tested.
//
// Nothing in this package knows a provider's wire format. Adapters extract
// (code, message, pending) triples from their responses and hand them in.
package resultcode

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Class is the platform's decision about a provider code.
type Class string

const (
	ClassSuccess            Class = "SUCCESS"
	ClassPending            Class = "PENDING"
	ClassBusinessRejection  Class = "BUSINESS_REJECTION"
	ClassNotFound           Class = "NOT_FOUND"
	ClassInProgressConflict Class = "IN_PROGRESS_CONFLICT"
	ClassRateLimited        Class = "RATE_LIMITED"
	ClassTransient          Class = "TRANSIENT"
	ClassProviderFault      Class = "PROVIDER_FAULT"

	// The two classes below are never stored on a registry row. They describe
	// answers the registry could not classify.

	// ClassUnmapped is a code absent from the registry. Loud and non-retryable:
	// a default is how a decline becomes a retry and a retry a duplicate
	// activation.
	ClassUnmapped Class = "UNMAPPED"
	// ClassAuthFailure is the provider refusing our credential.
	ClassAuthFailure Class = "AUTH_FAILURE"
)

// storable are the classes a registry row may carry.
var storable = map[Class]bool{
	ClassSuccess: true, ClassPending: true, ClassBusinessRejection: true,
	ClassNotFound: true, ClassInProgressConflict: true, ClassRateLimited: true,
	ClassTransient: true, ClassProviderFault: true,
}

// Severity is the provider's own grading of a code.
type Severity string

const (
	SeverityInfo    Severity = "INFO"
	SeverityWarning Severity = "WARNING"
	SeverityError   Severity = "ERROR"
)

var validSeverities = map[Severity]bool{SeverityInfo: true, SeverityWarning: true, SeverityError: true}

var (
	ErrIncomplete        = errors.New("a result code requires a code, a code family, a message and a source document")
	ErrInvalidClass      = errors.New("unrecognised outcome class")
	ErrInvalidSeverity   = errors.New("severity must be INFO, WARNING or ERROR")
	ErrWarningNotSuccess = errors.New("a WARNING row must classify as SUCCESS or PENDING: a warning that refuses the request is an error")
	ErrEmptyImport       = errors.New("an import must contain at least one result code")
	ErrDuplicateInBatch  = errors.New("the import contains the same code and message match twice")
	ErrConnectorUnknown  = errors.New("connector not found")
)

// Entry is one registry row.
type Entry struct {
	ResultCodeID          string    `json:"result_code_id"`
	TenantID              string    `json:"tenant_id"`
	ConnectorID           string    `json:"connector_id"`
	Code                  string    `json:"code"`
	MessageMatch          string    `json:"message_match,omitempty"`
	CodeFamily            string    `json:"code_family"`
	Severity              Severity  `json:"severity"`
	Class                 Class     `json:"outcome_class"`
	ProviderResubmittable *bool     `json:"provider_resubmittable,omitempty"`
	RequiresEscalation    bool      `json:"requires_escalation"`
	Message               string    `json:"message"`
	Reason                string    `json:"reason,omitempty"`
	ActionToFix           string    `json:"action_to_fix,omitempty"`
	SourceDocument        string    `json:"source_document"`
	SourceVersion         string    `json:"source_version,omitempty"`
	IsActive              bool      `json:"is_active"`
	Version               int       `json:"version"`
	CreatedAt             time.Time `json:"created_at"`
	CreatedBy             string    `json:"created_by"`
	UpdatedAt             time.Time `json:"updated_at"`
	UpdatedBy             string    `json:"updated_by"`
}

// Normalize trims the fields that identify a row, so " GENS-0013" and
// "GENS-0013" cannot become two rows.
func (e *Entry) Normalize() {
	e.Code = strings.TrimSpace(e.Code)
	e.MessageMatch = strings.TrimSpace(e.MessageMatch)
	e.CodeFamily = strings.ToUpper(strings.TrimSpace(e.CodeFamily))
	e.Severity = Severity(strings.ToUpper(strings.TrimSpace(string(e.Severity))))
	e.Class = Class(strings.ToUpper(strings.TrimSpace(string(e.Class))))
	e.Message = strings.TrimSpace(e.Message)
	e.SourceDocument = strings.TrimSpace(e.SourceDocument)
}

// Validate checks a row before it is stored.
func (e Entry) Validate() error {
	if e.Code == "" || e.CodeFamily == "" || e.Message == "" || e.SourceDocument == "" {
		return ErrIncomplete
	}
	if !storable[e.Class] {
		return ErrInvalidClass
	}
	if !validSeverities[e.Severity] {
		return ErrInvalidSeverity
	}
	if e.Severity == SeverityWarning && e.Class != ClassSuccess && e.Class != ClassPending {
		return ErrWarningNotSuccess
	}
	return nil
}

// Key identifies a row within one connector's registry.
func (e Entry) Key() string { return e.Code + "\x00" + strings.ToLower(e.MessageMatch) }

// ValidateBatch validates an import as a whole: every row valid, no row twice.
func ValidateBatch(entries []Entry) error {
	if len(entries) == 0 {
		return ErrEmptyImport
	}
	seen := make(map[string]bool, len(entries))
	for i := range entries {
		entries[i].Normalize()
		if err := entries[i].Validate(); err != nil {
			return &RowError{Index: i, Code: entries[i].Code, Err: err}
		}
		k := entries[i].Key()
		if seen[k] {
			return &RowError{Index: i, Code: entries[i].Code, Err: ErrDuplicateInBatch}
		}
		seen[k] = true
	}
	return nil
}

// RowError locates a validation failure in an import, so an operator fixing a
// 200-row file is told which row.
type RowError struct {
	Index int
	Code  string
	Err   error
}

func (e *RowError) Error() string {
	return "row " + strconv.Itoa(e.Index) + " (" + e.Code + "): " + e.Err.Error()
}
func (e *RowError) Unwrap() error { return e.Err }

// ImportResult reports what an import changed.
type ImportResult struct {
	Created   int `json:"created"`
	Updated   int `json:"updated"`
	Unchanged int `json:"unchanged"`
	// ChangedCodes lists the codes created or updated, for the audit event.
	ChangedCodes []string `json:"changed_codes,omitempty"`
}

// Changed reports whether an import altered anything.
func (r ImportResult) Changed() bool { return r.Created+r.Updated > 0 }

// Repository stores the registry. Every method is tenant-scoped by context.
type Repository interface {
	// List returns a connector's active rows.
	List(ctx context.Context, connectorID string) ([]Entry, error)
	// ForCode returns the active rows for one code — the default row and any
	// message-specific ones.
	ForCode(ctx context.Context, connectorID, code string) ([]Entry, error)
	// Import upserts rows by (code, message_match). Rows absent from the import
	// are left alone: an import adds and corrects, it does not silently retire
	// codes a partial document happened not to mention.
	Import(ctx context.Context, connectorID, actor string, entries []Entry) (ImportResult, error)
}

// Select picks the row that applies to a message: a message-specific row whose
// match text the message contains wins over the code's default row. Returns nil
// when nothing applies.
func Select(rows []Entry, message string) *Entry {
	msg := strings.ToLower(message)
	var fallback *Entry
	for i := range rows {
		r := &rows[i]
		if !r.IsActive {
			continue
		}
		if r.MessageMatch == "" {
			fallback = r
			continue
		}
		if msg != "" && strings.Contains(msg, strings.ToLower(r.MessageMatch)) {
			return r
		}
	}
	return fallback
}
