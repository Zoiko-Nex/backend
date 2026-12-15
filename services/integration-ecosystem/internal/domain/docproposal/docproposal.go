// Package docproposal models an AI-assisted reading of a carrier's API
// documentation, and the human review that turns it into capability-matrix
// entries.
//
// What this does and does not claim:
//
//	It proposes CONFIGURATION — operation names, methods, path templates, and an
//	effect classification. It never proposes code. The anti-corruption layer for
//	a provider (result-code taxonomy, OUTCOME_UNKNOWN semantics, reconciliation
//	against the provider's own state) stays a written adapter, because those are
//	judgements about what a provider means when it fails, and a wrong judgement
//	there double-provisions a subscriber or leaks revenue silently.
//
//	Nothing it proposes is trusted. Every operation arrives UNCERTIFIED, carries
//	the documentation snippet it was derived from, and is applied only for the
//	items a human explicitly selects. An AI reading of a document is evidence
//	that an operation probably exists — it is not evidence that calling it does
//	what the document says.
//
// The separation matters because the capability matrix is an allowlist: an
// entry here authorises a real call against a real carrier. Seeding it from a
// model that has never spoken to that carrier is useful precisely as long as it
// stays a proposal.
package docproposal

import (
	"context"
	"errors"
	"strings"
	"time"
)

var (
	ErrProposalNotFound  = errors.New("proposal not found")
	ErrNotReviewable     = errors.New("this proposal has already been applied or discarded")
	ErrNothingSelected   = errors.New("select at least one operation to apply")
	ErrDocumentEmpty     = errors.New("paste the provider's API documentation first")
	ErrDocumentTooLarge  = errors.New("the documentation is too large to analyse in one pass")
	ErrAnalyserDisabled  = errors.New("AI document analysis is not configured on this deployment")
	ErrUnknownOperations = errors.New("one or more selected operations do not belong to this proposal")
)

// MaxDocumentBytes bounds a single submission. Beyond this the operator should
// paste the section that describes the operations rather than an entire
// developer portal — a larger document does not produce a better reading, it
// produces a more expensive one with more room to drift.
const MaxDocumentBytes = 400_000

// Proposal lifecycle.
const (
	StateDraft     = "DRAFT"     // analysed, awaiting human review
	StateApplied   = "APPLIED"   // some or all operations registered
	StateDiscarded = "DISCARDED" // rejected outright
)

// Effect classes, mirrored from the adapter catalogue vocabulary. The model
// classifies the effect; retryability is DERIVED from it and is never something
// the model chooses, because "is this safe to repeat" is a property of what the
// call does, not of how the documentation is worded.
const (
	EffectRead         = "READ"
	EffectReversible   = "MUTATE_REVERSIBLE"
	EffectIrreversible = "MUTATE_IRREVERSIBLE"
	EffectCommercial   = "COMMERCIAL"
	EffectNotify       = "NOTIFY"
	EffectConfig       = "CONFIG"
	EffectBatchSubmit  = "BATCH_SUBMIT"
)

// ValidEffects is the closed set the analyser may return.
var ValidEffects = map[string]bool{
	EffectRead:         true,
	EffectReversible:   true,
	EffectIrreversible: true,
	EffectCommercial:   true,
	EffectNotify:       true,
	EffectConfig:       true,
	EffectBatchSubmit:  true,
}

// RetryableFor reports whether an effect class may be retried automatically.
//
// Only reads, matching the adapter catalogue rule exactly. An unrecognised
// effect is treated as not retryable: the failure mode of wrongly retrying a
// mutating call is a duplicate provisioning or a duplicate charge, and the
// failure mode of wrongly not retrying a read is one extra manual attempt.
func RetryableFor(effect string) bool { return effect == EffectRead }

// ProposedOperation is one operation the analyser believes the documentation
// describes.
type ProposedOperation struct {
	ItemID        string `json:"item_id"`
	ProposalID    string `json:"proposal_id"`
	OperationName string `json:"operation_name"`
	HTTPMethod    string `json:"http_method"`
	PathTemplate  string `json:"path_template"`
	Effect        string `json:"effect"`
	// IsRetryable is derived from Effect, never supplied by the analyser.
	IsRetryable bool   `json:"is_retryable"`
	Description string `json:"description,omitempty"`

	// Evidence is the snippet of the submitted documentation this operation was
	// read from. It exists so a reviewer can check the claim against the source
	// instead of trusting it — without it, reviewing fifty proposed operations
	// degenerates into clicking "select all", which is the failure this whole
	// flow is meant to prevent.
	Evidence string `json:"evidence,omitempty"`

	// Confidence is the analyser's own estimate, LOW / MEDIUM / HIGH. It ranks
	// what to read first; it does not gate anything, because a confident
	// misreading is still a misreading.
	Confidence string `json:"confidence,omitempty"`

	// Concern records something the reviewer should know: an inferred path
	// parameter, an operation the document only implies, an auth requirement
	// stated elsewhere. Empty when the analyser had nothing to flag.
	Concern string `json:"concern,omitempty"`

	Selected bool   `json:"selected"`
	Applied  bool   `json:"applied"`
	SkipNote string `json:"skip_note,omitempty"`
}

// Validate checks one proposed operation is structurally usable before it is
// ever shown for review. A malformed proposal is dropped rather than displayed,
// because a reviewer cannot sensibly approve an operation with no method.
func (o *ProposedOperation) Validate() error {
	if strings.TrimSpace(o.OperationName) == "" {
		return errors.New("operation name is required")
	}
	if strings.TrimSpace(o.PathTemplate) == "" {
		return errors.New("path template is required")
	}
	if !strings.HasPrefix(o.PathTemplate, "/") {
		return errors.New("path template must start with /")
	}
	switch strings.ToUpper(o.HTTPMethod) {
	case "GET", "POST", "PUT", "PATCH", "DELETE":
	default:
		return errors.New("unsupported HTTP method: " + o.HTTPMethod)
	}
	if !ValidEffects[o.Effect] {
		return errors.New("unrecognised effect class: " + o.Effect)
	}
	return nil
}

// Proposal is one analysed document awaiting review.
type Proposal struct {
	ProposalID  string `json:"proposal_id"`
	ConnectorID string `json:"connector_id"`
	TenantID    string `json:"tenant_id"`

	// DocumentDigest identifies the submitted text without storing it twice.
	DocumentDigest string `json:"document_digest"`
	DocumentBytes  int    `json:"document_bytes"`

	// Model and analysed-at make the reading reproducible and auditable: a
	// proposal reviewed six months from now should say what produced it.
	Model      string    `json:"model"`
	AnalysedAt time.Time `json:"analysed_at"`

	// DetectedAuth is what the analyser believes the provider requires. It is
	// informational only — credentials are submitted through the audited
	// credential API, and nothing here configures authentication.
	DetectedAuth string `json:"detected_auth,omitempty"`
	DetectedBase string `json:"detected_base_url,omitempty"`

	// Summary is the analyser's own account of what it read and what it could
	// not determine. The second half matters more than the first.
	Summary string `json:"summary,omitempty"`

	State        string     `json:"state"`
	CreatedBy    string     `json:"created_by"`
	CreatedAt    time.Time  `json:"created_at"`
	ReviewedBy   string     `json:"reviewed_by,omitempty"`
	ReviewedAt   *time.Time `json:"reviewed_at,omitempty"`
	AppliedCount int        `json:"applied_count"`

	Operations []ProposedOperation `json:"operations,omitempty"`
}

// CanReview reports whether this proposal is still open for a decision.
func (p *Proposal) CanReview() error {
	if p.State != StateDraft {
		return ErrNotReviewable
	}
	return nil
}

// Repository persists proposals and their operations.
type Repository interface {
	Create(ctx context.Context, p *Proposal) error
	GetByID(ctx context.Context, proposalID string) (*Proposal, error)
	ListByConnector(ctx context.Context, connectorID string) ([]Proposal, error)
	MarkApplied(ctx context.Context, proposalID, reviewedBy string, appliedItemIDs []string, at time.Time) error
	MarkDiscarded(ctx context.Context, proposalID, reviewedBy string, at time.Time) error
}

// Analyser reads provider documentation and proposes operations.
//
// An interface rather than a concrete client so the usecase can be tested
// without a network call, and so a deployment with no model configured fails
// with ErrAnalyserDisabled rather than a nil dereference.
type Analyser interface {
	Analyse(ctx context.Context, in AnalyseInput) (*AnalyseResult, error)
	ModelID() string
}

// AnalyseInput is what the analyser is given. ProviderName and BaseURL are
// context, not instructions — the document is the source of truth.
type AnalyseInput struct {
	ProviderName string
	BaseURL      string
	Document     string
}

// AnalyseResult is the analyser's reading, before validation or review.
type AnalyseResult struct {
	DetectedAuth    string
	DetectedBaseURL string
	Summary         string
	Operations      []ProposedOperation
}
