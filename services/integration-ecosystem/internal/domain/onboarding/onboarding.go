// Package onboarding covers the two controls that stand between "a connector row
// exists" and "ZoikoNex may call a provider with real credentials on a tenant's
// behalf":
//
//	ED-2026-08 §4.4 — credentials arrive through an audited API and are never
//	                  readable afterwards. Only metadata is exposed.
//	ED-2026-08 §10  — activation is maker–checker with mandatory automated
//	                  qualification. "No production supplier connection may be
//	                  activated by an unrestricted button press", and the identity
//	                  that creates a connection cannot be its own checker.
//
// Both are what make the connector onboarding UI safe to expose to a tenant.
package onboarding

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ─── Credential metadata (§4.4) ───────────────────────────────────────────────

// Credential statuses.
const (
	CredActive      = "ACTIVE"
	CredRotated     = "ROTATED"
	CredRevoked     = "REVOKED"
	CredCompromised = "COMPROMISED"
)

// Environments. §4.4: production credentials are environment-scoped and
// unavailable on ordinary developer workstations, so the two never share a row.
const (
	EnvSandbox    = "SANDBOX"
	EnvProduction = "PRODUCTION"
)

var (
	ErrCredentialNotFound  = errors.New("credential not found")
	ErrInvalidEnvironment  = errors.New("environment must be SANDBOX or PRODUCTION")
	ErrCredentialsDisabled = errors.New("credential submission is not configured on this deployment: Vault is required to store credentials") // ED-2026-08 §4.4
)

// Credential is the metadata record. There is no secret field, by design — see
// the migration comment on integration.connector_credentials.
type Credential struct {
	CredentialID         string     `json:"credential_id"`
	ConnectorID          string     `json:"connector_id"`
	TenantID             string     `json:"tenant_id"`
	DataResidencyRegion  string     `json:"data_residency_region"`
	Environment          string     `json:"environment"`
	CredentialType       string     `json:"credential_type"`
	VaultPath            string     `json:"-"` // internal: never returned to a caller
	Fingerprint          string     `json:"fingerprint"`
	HintSuffix           string     `json:"hint_suffix,omitempty"`
	Status               string     `json:"status"`
	CompromisedAt        *time.Time `json:"compromised_at,omitempty"`
	CompromiseNote       string     `json:"compromise_note,omitempty"`
	ExpiresAt            *time.Time `json:"expires_at,omitempty"`
	LastUsedAt           *time.Time `json:"last_used_at,omitempty"`
	RotatedAt            *time.Time `json:"rotated_at,omitempty"`
	ReplacesCredentialID string     `json:"replaces_credential_id,omitempty"`
	SubmittedBy          string     `json:"submitted_by"`
	RevokedBy            string     `json:"revoked_by,omitempty"`
	EvidenceRef          string     `json:"evidence_ref,omitempty"`
	CorrelationID        string     `json:"correlation_id,omitempty"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
	Version              int        `json:"version"`
}

// PublicFingerprint returns a truncated digest for display. The full digest is
// kept internal: it is not reversible, but it is a stable identifier for the
// secret and there is no reason to hand it out in full.
func (c *Credential) PublicFingerprint() string {
	if len(c.Fingerprint) < 16 {
		return c.Fingerprint
	}
	return c.Fingerprint[:16]
}

var environments = []string{EnvSandbox, EnvProduction}

// Environments lists the accepted environment values.
func Environments() []string { return slices.Clone(environments) }

// ValidateEnvironment normalises and checks the environment. An empty value is
// refused: defaulting it to PRODUCTION let an unstated environment reach live
// credentials and live activation.
func ValidateEnvironment(env string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(env)) {
	case EnvProduction:
		return EnvProduction, nil
	case EnvSandbox:
		return EnvSandbox, nil
	default:
		return "", ErrInvalidEnvironment
	}
}

// CredentialRepository persists credential metadata. Tenant-scoped from context.
type CredentialRepository interface {
	Create(ctx context.Context, c *Credential) error
	GetActive(ctx context.Context, connectorID, environment string) (*Credential, error)
	GetByID(ctx context.Context, credentialID string) (*Credential, error)
	ListByConnector(ctx context.Context, connectorID string) ([]Credential, error)
	// MarkStatus transitions a credential and records who did it. Used for
	// rotation (ROTATED), revocation (REVOKED) and §13.3 compromise handling.
	MarkStatus(ctx context.Context, credentialID, status, actor, note string) error
	// TouchLastUsed records use. Best-effort: a failure here must never fail the
	// provider call it is describing.
	TouchLastUsed(ctx context.Context, credentialID string, at time.Time) error
}

// ─── Maker–checker activation (§10) ───────────────────────────────────────────

// Activation states.
const (
	ActDraft     = "DRAFT"
	ActQualified = "QUALIFIED"
	ActApproved  = "APPROVED"
	ActActivated = "ACTIVATED"
	ActRejected  = "REJECTED"
	ActWithdrawn = "WITHDRAWN"
)

// Qualification results (§10 stage 2).
const (
	QualPending = "PENDING"
	QualPassed  = "PASSED"
	QualFailed  = "FAILED"
)

// Approval roles. Stages 3 and 4 are always required; stage 5 roles are
// conditional on what the connection touches.
const (
	ApprovalOperational = "OPERATIONAL"
	ApprovalBusiness    = "BUSINESS"
	ApprovalSecurity    = "SECURITY"
	ApprovalPrivacy     = "PRIVACY"
	ApprovalFinance     = "FINANCE"
	ApprovalLegal       = "LEGAL"
	ApprovalCompliance  = "COMPLIANCE"
)

var (
	ErrActivationNotFound  = errors.New("activation request not found")
	ErrMakerCannotCheck    = errors.New("the person who created or last materially changed this connection cannot approve it; another user must") // ED-2026-08 §10
	ErrQualificationNeeded = errors.New("automated qualification has not passed; run it and fix what it reports first")                           // ED-2026-08 §10 stage 2
	ErrApprovalsIncomplete = errors.New("mandatory approvals are incomplete")
	ErrAlreadyActivated    = errors.New("activation request has already been actioned")
	ErrInvalidApprovalRole = errors.New("unknown approval role")
	// ErrRoleAlreadyDecided: a recorded decision is final. Letting a role be
	// re-decided let one approver silently overwrite another's decision.
	// ErrActivationAlreadyOpen: one open request per connector and environment.
	// Two staff (or the wizard and the modal) used to open parallel requests.
	ErrActivationAlreadyOpen = errors.New("an activation request for this connector and environment is already open")
	ErrRoleAlreadyDecided    = errors.New("this approval role has already been decided; a change needs a new activation request")
	// ErrApproverAlreadySigned: one identity signs one role. Otherwise a single
	// platform admin could sign every role and the approval set would be one
	// person's opinion recorded six times.
	ErrApproverAlreadySigned = errors.New("you have already signed another approval role on this request; each role needs a different person") // ED-2026-08 §10
)

// Super-admin override (product decision, 2026-12-15): a super-admin may run
// every stage of a request alone, in any environment, by giving a reason. The
// identity rules above are what it lifts; every other condition (qualification
// passed, every mandatory role decided, topology complete) still applies. The
// reason is stored on the stage it was used for and carried on its event, so
// a solo run is never indistinguishable from an independent one.
const (
	MinOverrideReason = 10
	MaxOverrideReason = 500
)

// Activation is one maker–checker run for one connector in one environment.
type Activation struct {
	ActivationID        string     `json:"activation_id"`
	ConnectorID         string     `json:"connector_id"`
	TenantID            string     `json:"tenant_id"`
	Environment         string     `json:"environment"`
	MakerIdentity       string     `json:"maker_identity"`
	MakerAt             time.Time  `json:"maker_at"`
	AdapterVersion      string     `json:"adapter_version,omitempty"`
	QualificationStatus string     `json:"qualification_status"`
	QualificationSuite  string     `json:"qualification_suite,omitempty"`
	QualificationDigest string     `json:"qualification_digest,omitempty"`
	QualificationAt     *time.Time `json:"qualification_at,omitempty"`
	// QualificationOverride is the super-admin's reason for recording the
	// qualification on a request they opened; empty when the rule held.
	QualificationOverride string     `json:"qualification_override,omitempty"`
	ApprovalsComplete     bool       `json:"approvals_complete"`
	CheckerIdentity       string     `json:"checker_identity,omitempty"`
	CheckedAt             *time.Time `json:"checked_at,omitempty"`
	// CheckerOverride is the super-admin's reason for activating a request they
	// opened or signed; empty when the rule held.
	CheckerOverride string    `json:"checker_override,omitempty"`
	State           string    `json:"state"`
	RejectReason    string    `json:"reject_reason,omitempty"`
	EvidenceRef     string    `json:"evidence_ref,omitempty"`
	CorrelationID   string    `json:"correlation_id,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	Version         int       `json:"version"`

	// Approvals is populated on read.
	Approvals []Approval `json:"approvals,omitempty"`
}

// Approval is one stage-3/4/5 decision.
type Approval struct {
	ApprovalID       string `json:"approval_id"`
	ActivationID     string `json:"activation_id"`
	TenantID         string `json:"tenant_id"`
	ApprovalRole     string `json:"approval_role"`
	ApproverIdentity string `json:"approver_identity"`
	Decision         string `json:"decision"`
	Note             string `json:"note,omitempty"`
	EvidenceRef      string `json:"evidence_ref,omitempty"`
	// Override is the super-admin's reason for signing a role the identity
	// rules would have refused them; empty when the rules held.
	Override  string    `json:"override,omitempty"`
	DecidedAt time.Time `json:"decided_at"`
}

// RequiredApprovals computes which roles must sign off for this connection.
//
// Stages 3 (OPERATIONAL) and 4 (BUSINESS) are always required. Stage 5 roles are
// conditional, and the conditions come straight from §10: new auth/security
// boundaries, Restricted data, KYC/payments, ZOIKO_MANAGED resale, regulated
// funds flow, or a new privacy posture.
//
// Computed rather than configured, so a connector cannot be onboarded past a
// domain approver by leaving a checkbox unticked.
func RequiredApprovals(connectorType, tenancyMode, fundsFlowMode, revenuePresentation string, handlesPersonalData bool) []string {
	required := []string{ApprovalOperational, ApprovalBusiness}

	isPaymentLike := connectorType == "PAYMENT_GATEWAY" || connectorType == "MOBILE_MONEY"
	isKYC := connectorType == "KYC_VENDOR"
	movesFunds := fundsFlowMode != "" && !strings.EqualFold(fundsFlowMode, "no funds")

	// Payments and KYC always touch Restricted data and a regulated posture.
	if isPaymentLike || isKYC || movesFunds {
		required = append(required, ApprovalSecurity, ApprovalCompliance, ApprovalLegal)
	}
	// Any funds-flow topology needs a written Legal/Compliance classification
	// (§4.2) and a Finance view on presentation.
	if isPaymentLike || movesFunds {
		required = append(required, ApprovalFinance)
	}
	// ZOIKO_MANAGED means Zoiko contracts and may resell, so §4.3 requires a
	// principal-agent determination before production enablement.
	if tenancyMode == "ZOIKO_MANAGED" {
		required = appendUnique(required, ApprovalFinance)
		required = appendUnique(required, ApprovalLegal)
	}
	// UNDER_REVIEW is fail-closed for a resale arrangement (§4.3), so Finance must
	// have signed before activation regardless of type.
	if strings.EqualFold(revenuePresentation, "UNDER_REVIEW") {
		required = appendUnique(required, ApprovalFinance)
	}
	if handlesPersonalData || isKYC {
		required = appendUnique(required, ApprovalPrivacy)
	}
	return required
}

func appendUnique(list []string, v string) []string {
	for _, existing := range list {
		if existing == v {
			return list
		}
	}
	return append(list, v)
}

var approvalRoles = []string{ApprovalOperational, ApprovalBusiness, ApprovalSecurity,
	ApprovalPrivacy, ApprovalFinance, ApprovalLegal, ApprovalCompliance}

// ApprovalRoles lists every approval role. Which are required for a given
// request depends on what the connection touches.
func ApprovalRoles() []string { return slices.Clone(approvalRoles) }

// ValidateApprovalRole guards the role vocabulary.
func ValidateApprovalRole(role string) error {
	if slices.Contains(approvalRoles, strings.ToUpper(strings.TrimSpace(role))) {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrInvalidApprovalRole, role)
}

// CanActivate reports whether a checker may activate this request.
//
// The three conditions §10 imposes, checked in the order that gives the clearest
// error: the request must still be open, qualification must have passed, and the
// mandatory approvals must all be present and positive. The maker/checker
// identity rule is enforced separately because it needs the checker's identity.
func (a *Activation) CanActivate(required []string) error {
	if a.State == ActActivated || a.State == ActRejected || a.State == ActWithdrawn {
		return ErrAlreadyActivated
	}
	if a.QualificationStatus != QualPassed {
		return ErrQualificationNeeded
	}

	granted := make(map[string]bool, len(a.Approvals))
	for _, ap := range a.Approvals {
		if ap.Decision == "APPROVED" {
			granted[ap.ApprovalRole] = true
		}
		if ap.Decision == "REJECTED" {
			return fmt.Errorf("%w: %s rejected: %s", ErrApprovalsIncomplete, ap.ApprovalRole, ap.Note)
		}
	}
	var missing []string
	for _, role := range required {
		if !granted[role] {
			missing = append(missing, role)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: awaiting %s", ErrApprovalsIncomplete, strings.Join(missing, ", "))
	}
	return nil
}

// CanRecordApproval enforces independent review at stages 3–5: each role is
// decided once, and by a different identity from every other role.
//
// override lifts the different-identity rule only; a role is still decided once.
func (a *Activation) CanRecordApproval(role, approverIdentity string, override bool) error {
	for _, ap := range a.Approvals {
		if ap.ApprovalRole == role {
			return fmt.Errorf("%w: %s was %s by %s", ErrRoleAlreadyDecided, role, strings.ToLower(ap.Decision), ap.ApproverIdentity)
		}
		if !override && strings.EqualFold(ap.ApproverIdentity, approverIdentity) {
			return fmt.Errorf("%w: %s already signed %s", ErrApproverAlreadySigned, approverIdentity, ap.ApprovalRole)
		}
	}
	return nil
}

// AssertChecker enforces the §10 hard rule. Compared case-insensitively because
// identities arrive from JWT claims and casing is not guaranteed stable.
//
// An approver at any stage also cannot be the checker: a single person moving a
// connection through qualification, approval and activation is precisely the
// self-approval the control exists to prevent.
func (a *Activation) AssertChecker(checkerIdentity string) error {
	if checkerIdentity == "" {
		return ErrMakerCannotCheck
	}
	if strings.EqualFold(checkerIdentity, a.MakerIdentity) {
		return ErrMakerCannotCheck
	}
	for _, ap := range a.Approvals {
		if strings.EqualFold(checkerIdentity, ap.ApproverIdentity) {
			return fmt.Errorf("%w: %s already signed as %s",
				ErrMakerCannotCheck, checkerIdentity, ap.ApprovalRole)
		}
	}
	return nil
}

// ActivationRepository persists the maker–checker record.
type ActivationRepository interface {
	Create(ctx context.Context, a *Activation) error
	GetByID(ctx context.Context, activationID string) (*Activation, error)
	ListByConnector(ctx context.Context, connectorID string) ([]Activation, error)
	Update(ctx context.Context, a *Activation) error
	AddApproval(ctx context.Context, ap *Approval) error
	ListApprovals(ctx context.Context, activationID string) ([]Approval, error)
}
