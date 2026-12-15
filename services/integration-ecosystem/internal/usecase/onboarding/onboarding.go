// Package onboarding orchestrates connector onboarding: credential submission
// (ED-2026-08 §4.4) and maker–checker activation (§10).
//
// This is what makes a self-service "connect Stripe" screen safe. The two rules
// that shape every method here:
//
//   - A submitted secret goes to Vault and is then unreachable. Nothing in this
//     package returns it, logs it, or persists it outside Vault.
//   - Activation requires a different human from the one who configured it, after
//     automated qualification has passed and every conditionally-required domain
//     approver has signed.
package onboarding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	dom "zoikonex/integration-ecosystem/internal/domain/onboarding"
	"zoikonex/integration-ecosystem/internal/domain/outbox"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

var (
	ErrConnectorNotFound  = errors.New("connector not found")
	ErrTopologyIncomplete = errors.New("connection topology is incomplete: set tenancy_mode, funds_flow_mode, merchant_or_payee_role, regulated_role, data_processing_role, revenue_presentation and arrangement_version before production activation") // ED-2026-08 §4.1
	ErrRevenueUnderReview = errors.New("revenue_presentation is UNDER_REVIEW, which blocks a resale arrangement; set it to its decided value first")                                                                                                    // ED-2026-08 §4.3
	ErrNoCredential       = errors.New("no ACTIVE credential is installed for this environment")
)

// SubmitCredentialRequest carries a secret for exactly one request.
type SubmitCredentialRequest struct {
	ConnectorID    string
	Environment    string
	CredentialType string
	Material       domcred.Material
	ExpiresAt      *time.Time
	SubmittedBy    string
	CorrelationID  string
}

// Usecase is the onboarding port.
type Usecase interface {
	SubmitCredential(ctx context.Context, req SubmitCredentialRequest) (*dom.Credential, error)
	ListCredentials(ctx context.Context, connectorID string) ([]dom.Credential, error)
	RevokeCredential(ctx context.Context, credentialID, actor, note string, compromised bool) error

	RequestActivation(ctx context.Context, connectorID, environment, adapterVersion, maker, correlationID string) (*dom.Activation, error)
	RecordQualification(ctx context.Context, activationID, suite, digest string, passed bool, recordedBy string) (*dom.Activation, error)
	// Withdraw closes an open request without activating it.
	Withdraw(ctx context.Context, activationID, actor, reason string) (*dom.Activation, error)
	Approve(ctx context.Context, activationID, role, approver, decision, note string) (*dom.Activation, error)
	Activate(ctx context.Context, activationID, checker string) (*dom.Activation, error)
	GetActivation(ctx context.Context, activationID string) (*dom.Activation, error)
	ListActivations(ctx context.Context, connectorID string) ([]dom.Activation, error)
	// RequiredApprovals exposes the computed approver set so a UI can show what
	// is still outstanding instead of guessing.
	RequiredApprovals(ctx context.Context, connectorID string) ([]string, error)
	// DeclareTopology sets the commercial details of a connector that is not live.
	DeclareTopology(ctx context.Context, connectorID string, t Topology, actor string) (*connector.Connector, error)
}

type usecase struct {
	creds           dom.CredentialRepository
	activations     dom.ActivationRepository
	connectors      connector.ConnectorRepository
	connectorUC     ConnectorActivator
	writer          domcred.Writer
	outboxRepo      outbox.OutboxRepository
	txManager       postgres.TxManager
	vaultMount      string
	newID           func() string
	testSubscribers TestSubscriberLister
}

// ConnectorActivator is the narrow slice of the connector usecase this package
// needs. Declared here rather than importing the whole usecase so onboarding
// cannot accidentally drive other connector lifecycle transitions.
// TestSubscriberLister reads a connector's registered UAT subscribers.
type TestSubscriberLister interface {
	List(ctx context.Context, connectorID string) ([]guardrail.TestSubscriber, error)
}

// ErrNoTestSubscribers refuses a UAT request that could test nothing.
var ErrNoTestSubscribers = errors.New("this connector runs UAT on production and has no registered test subscribers; register the UAT SIMs first") // ZN-INT-IDD-001 §15

// ErrUATNotFromLive refuses a SANDBOX request for a connector already certified
// or live: UAT cannot be reopened under a live connection, and the request
// could never complete.
var ErrUATNotFromLive = errors.New("a SANDBOX request needs a connector in DRAFT, CONTRACTED or SANDBOX")

// ErrQualificationAfterApproval refuses re-qualifying a request someone has
// already approved: they approved the evidence that was there.
var ErrQualificationAfterApproval = errors.New("qualification cannot change once approvals have been recorded; withdraw the request and open a new one")

// ErrWithdrawReason requires a reason for withdrawing a request.
var ErrWithdrawReason = errors.New("a withdrawal needs a reason")

// ErrInvalidCredentialMaterial wraps whatever is wrong with submitted
// credential material, so the caller is told what to fix.
var ErrInvalidCredentialMaterial = errors.New("invalid credential")

// ErrInvalidDecision is an approval decision other than APPROVED or REJECTED.
var ErrInvalidDecision = errors.New("decision must be APPROVED or REJECTED")

// ErrQualificationEvidence refuses a qualification with nothing behind it.
var ErrQualificationEvidence = errors.New("qualification needs the suite that ran and the digest of its results")

// ErrQualificationRecorder refuses a maker recording their own qualification.
var ErrQualificationRecorder = errors.New("the person who opened the activation request cannot record its qualification; another user must") // ED-2026-08 §10

type ConnectorActivator interface {
	ActivateConnector(ctx context.Context, id string) error
	CertifyConnector(ctx context.Context, id, certifiedBy string) error
	OpenSandbox(ctx context.Context, id string) error
}

func NewUsecase(
	creds dom.CredentialRepository,
	activations dom.ActivationRepository,
	connectors connector.ConnectorRepository,
	connectorUC ConnectorActivator,
	writer domcred.Writer,
	outboxRepo outbox.OutboxRepository,
	txManager postgres.TxManager,
	vaultMount string,
	newID func() string,
	testSubscribers TestSubscriberLister,
) Usecase {
	return &usecase{
		creds: creds, activations: activations, connectors: connectors,
		connectorUC: connectorUC, writer: writer, outboxRepo: outboxRepo,
		txManager: txManager, vaultMount: vaultMount, newID: newID,
		testSubscribers: testSubscribers,
	}
}

// ─── Credentials (§4.4) ───────────────────────────────────────────────────────

// SubmitCredential writes the secret to Vault and records metadata only.
//
// Order matters. Vault is written FIRST, then metadata is committed. If the write
// succeeds and the commit fails we have an orphaned Vault entry, which is
// harmless — nothing references it. The reverse order would leave metadata
// claiming a credential exists when it does not, and the invocation path would
// then fail with a confusing "no credential at path".
func (u *usecase) SubmitCredential(ctx context.Context, req SubmitCredentialRequest) (*dom.Credential, error) {
	if u.writer == nil {
		return nil, dom.ErrCredentialsDisabled
	}

	env, err := dom.ValidateEnvironment(req.Environment)
	if err != nil {
		return nil, err
	}
	if err := req.Material.Validate(req.CredentialType); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidCredentialMaterial, err)
	}

	conn, err := u.connectors.GetByID(ctx, req.ConnectorID)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, ErrConnectorNotFound
	}

	// Derived, never caller-supplied: otherwise a tenant could aim a connector at
	// another tenant's Vault path.
	vaultPath := domcred.VaultPathFor(u.vaultMount, conn.TenantID, conn.ConnectorID, env)

	// The hint never comes from supplementary material (BT's apigw-client-id)
	// nor from a password, and the fingerprint covers every secret the
	// credential holds.
	now := time.Now().UTC()
	cred := &dom.Credential{
		CredentialID:        u.newID(),
		ConnectorID:         conn.ConnectorID,
		TenantID:            conn.TenantID,
		DataResidencyRegion: conn.DataResidencyRegion,
		Environment:         env,
		CredentialType:      req.CredentialType,
		VaultPath:           vaultPath,
		Fingerprint:         req.Material.FingerprintFor(req.CredentialType),
		HintSuffix:          domcred.DisplayHint(req.Material, req.CredentialType),
		Status:              dom.CredActive,
		ExpiresAt:           req.ExpiresAt,
		SubmittedBy:         req.SubmittedBy,
		CorrelationID:       req.CorrelationID,
		CreatedAt:           now,
		UpdatedAt:           now,
		Version:             1,
	}

	// Supersede any existing ACTIVE credential for this environment. Read before
	// the write so a failed Vault call leaves the old one untouched and live.
	existing, err := u.creds.GetActive(ctx, conn.ConnectorID, env)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		cred.ReplacesCredentialID = existing.CredentialID
	}

	if err := u.writer.Write(ctx, vaultPath, &domcred.Credential{
		Value:        req.Material.Value,
		HeaderName:   req.Material.HeaderName,
		Scheme:       req.Material.Scheme,
		ClientID:     req.Material.ClientID,
		ClientSecret: req.Material.ClientSecret,
		TokenURL:     req.Material.TokenURL,
		Scope:        req.Material.Scope,
		ClientCert:   req.Material.ClientCert,
		ClientKey:    req.Material.ClientKey,
		// JWT_PASSWORD_GRANT material. Omitting these stored an empty login for
		// every Nexus credential: the submission validated and fingerprinted the
		// password, then wrote nothing a login could use.
		Username: req.Material.Username,
		Password: req.Material.Password,
		LoginURL: req.Material.LoginURL,
	}); err != nil {
		// Deliberately does not wrap the provider error verbatim into a returned
		// message a tenant might see, in case a backend echoes submitted content.
		return nil, fmt.Errorf("failed to store credential in the secrets backend: %w", err)
	}

	err = u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		if existing != nil {
			// Must precede the insert: the partial unique index allows only one
			// ACTIVE row per (connector, environment).
			if err := u.creds.MarkStatus(ctx, existing.CredentialID, dom.CredRotated, req.SubmittedBy, "superseded by a new submission"); err != nil {
				return err
			}
		}
		if err := u.creds.Create(ctx, cred); err != nil {
			return err
		}

		// Point the connector at where the secret actually landed.
		//
		// Without this the two halves disagree: submission writes to the derived
		// path while the invocation layer reads connectors.vault_credential_path,
		// which at registration time is only a placeholder. The call would then
		// fail with "no credential found at the configured vault path" — correct
		// behaviour, but for an invisible reason.
		//
		// Production and sandbox occupy different columns because §4.4 keeps them
		// separately scoped; a production credential must not become reachable by
		// pointing a sandbox call at it.
		switch env {
		case dom.EnvProduction:
			conn.VaultCredentialPath = vaultPath
		case dom.EnvSandbox:
			conn.SandboxVaultPath = vaultPath
		}
		if err := u.connectors.Update(ctx, conn); err != nil {
			return err
		}

		return u.emit(ctx, "ConnectorCredentialSubmitted", cred.CredentialID, map[string]string{
			"connector_id":    cred.ConnectorID,
			"tenant_id":       cred.TenantID,
			"environment":     cred.Environment,
			"credential_type": cred.CredentialType,
			"fingerprint":     cred.PublicFingerprint(),
			"submitted_by":    cred.SubmittedBy,
		})
	})
	if err != nil {
		return nil, err
	}
	// The returned view follows the same rule as a listed one.
	view := *cred
	hideBroadbandHint(conn, &view)
	return &view, nil
}

func (u *usecase) ListCredentials(ctx context.Context, connectorID string) ([]dom.Credential, error) {
	creds, err := u.creds.ListByConnector(ctx, connectorID)
	if err != nil || len(creds) == 0 {
		return creds, err
	}
	conn, err := u.connectors.GetByID(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	for i := range creds {
		hideBroadbandHint(conn, &creds[i])
		hidePasswordHint(&creds[i])
	}
	return creds, nil
}

// hideBroadbandHint drops the display hint of an OAuth2 credential on a
// FIXED_BROADBAND connector (or on a connector that cannot be read, to fail
// closed). Such a credential holds BT's apigw-client-id in value, and records
// written before hints were taken from the client secret carry the last four
// characters of that id. They cannot be told apart from newer records, so no
// hint is shown for any of them. The stored record and the Vault secret are
// untouched; the fingerprint still identifies the credential.
func hideBroadbandHint(conn *connector.Connector, c *dom.Credential) {
	if c.CredentialType != "OAUTH2_CLIENT_CREDENTIALS" {
		return
	}
	if conn == nil || strings.EqualFold(strings.TrimSpace(conn.ConnectorType), string(pc.CapabilityFixedBroadband)) {
		c.HintSuffix = ""
	}
}

// hidePasswordHint drops the display hint of a password credential. Records
// stored before passwords stopped getting a hint carry its last four
// characters until migration 000031 clears them; this keeps them off the
// screen in the meantime.
func hidePasswordHint(c *dom.Credential) {
	if c.CredentialType == "JWT_PASSWORD_GRANT" {
		c.HintSuffix = ""
	}
}

// RevokeCredential removes the secret from Vault and records the transition.
//
// compromised follows §13.3: on credible suspicion the credential is presumed
// compromised, which is a distinct state from an orderly revocation because it
// opens a security incident.
func (u *usecase) RevokeCredential(ctx context.Context, credentialID, actor, note string, compromised bool) error {
	cred, err := u.creds.GetByID(ctx, credentialID)
	if err != nil {
		return err
	}
	if cred == nil {
		return dom.ErrCredentialNotFound
	}

	status := dom.CredRevoked
	eventType := "ConnectorCredentialRevoked"
	if compromised {
		status = dom.CredCompromised
		eventType = "ConnectorCredentialCompromised"
	}

	// Vault first: if this fails the credential is still usable, and reporting
	// success would leave a live secret marked revoked.
	if u.writer != nil {
		if err := u.writer.Delete(ctx, cred.VaultPath); err != nil {
			return fmt.Errorf("failed to remove credential from the secrets backend: %w", err)
		}
	}

	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.creds.MarkStatus(ctx, credentialID, status, actor, note); err != nil {
			return err
		}
		return u.emit(ctx, eventType, credentialID, map[string]string{
			"connector_id": cred.ConnectorID,
			"tenant_id":    cred.TenantID,
			"environment":  cred.Environment,
			"fingerprint":  cred.PublicFingerprint(),
			"actor":        actor,
		})
	})
}

// ─── Maker–checker activation (§10) ───────────────────────────────────────────

// RequestActivation is stage 1. It refuses to open a request for a connection
// whose §4.1 topology is incomplete, because the conditional approver set is
// computed from exactly those attributes — an incomplete topology would silently
// produce a shorter approval list.
func (u *usecase) RequestActivation(ctx context.Context, connectorID, environment, adapterVersion, maker, correlationID string) (*dom.Activation, error) {
	env, err := dom.ValidateEnvironment(environment)
	if err != nil {
		return nil, err
	}
	conn, err := u.connectors.GetByID(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, ErrConnectorNotFound
	}
	if env == dom.EnvProduction {
		if err := assertTopologyComplete(conn); err != nil {
			return nil, err
		}
	}
	if env == dom.EnvSandbox && conn.Status != connector.StatusDraft &&
		conn.Status != connector.StatusContracted && conn.Status != connector.StatusSandbox {
		return nil, ErrUATNotFromLive
	}
	// Where UAT runs on production (no provider sandbox), a SANDBOX request is
	// qualified with the production credential — there is no other — and only
	// makes sense once there are test subscribers to run it against.
	credentialEnv := env
	if env == dom.EnvSandbox && conn.UATMode == guardrail.UATProductionTestSubscribers {
		credentialEnv = dom.EnvProduction
		if u.testSubscribers == nil {
			return nil, ErrNoTestSubscribers
		}
		subs, err := u.testSubscribers.List(ctx, connectorID)
		if err != nil {
			return nil, err
		}
		if len(subs) == 0 {
			return nil, ErrNoTestSubscribers
		}
	}

	// A connection with no credential cannot pass qualification, so opening the
	// request would only produce a request that must be rejected.
	cred, err := u.creds.GetActive(ctx, connectorID, credentialEnv)
	if err != nil {
		return nil, err
	}
	if cred == nil {
		return nil, ErrNoCredential
	}

	now := time.Now().UTC()
	act := &dom.Activation{
		ActivationID:        u.newID(),
		ConnectorID:         conn.ConnectorID,
		TenantID:            conn.TenantID,
		Environment:         env,
		MakerIdentity:       maker,
		MakerAt:             now,
		AdapterVersion:      adapterVersion,
		QualificationStatus: dom.QualPending,
		State:               dom.ActDraft,
		CorrelationID:       correlationID,
		CreatedAt:           now,
		UpdatedAt:           now,
		Version:             1,
	}

	err = u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.activations.Create(ctx, act); err != nil {
			return err
		}
		return u.emit(ctx, "ConnectorActivationRequested", act.ActivationID, map[string]string{
			"connector_id": act.ConnectorID,
			"tenant_id":    act.TenantID,
			"environment":  act.Environment,
			"maker":        maker,
		})
	})
	if err != nil {
		return nil, err
	}
	return act, nil
}

// RecordQualification is stage 2: the automated suite result.
func (u *usecase) RecordQualification(ctx context.Context, activationID, suite, digest string, passed bool, recordedBy string) (*dom.Activation, error) {
	if strings.TrimSpace(suite) == "" || strings.TrimSpace(digest) == "" {
		return nil, ErrQualificationEvidence
	}
	var out *dom.Activation
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		act, err := u.activations.GetByID(ctx, activationID)
		if err != nil {
			return err
		}
		if act == nil {
			return dom.ErrActivationNotFound
		}
		if act.State == dom.ActActivated || act.State == dom.ActRejected || act.State == dom.ActWithdrawn {
			return dom.ErrAlreadyActivated
		}
		override := soloOverride(ctx)
		if recordedBy == "" || (override == "" && equalFold(recordedBy, act.MakerIdentity)) {
			return ErrQualificationRecorder
		}
		act.QualificationOverride = ""
		if equalFold(recordedBy, act.MakerIdentity) {
			act.QualificationOverride = override
		}
		if len(act.Approvals) > 0 {
			return ErrQualificationAfterApproval
		}

		now := time.Now().UTC()
		act.QualificationSuite = suite
		act.QualificationDigest = digest
		act.QualificationAt = &now
		if passed {
			act.QualificationStatus = dom.QualPassed
			act.State = dom.ActQualified
		} else {
			act.QualificationStatus = dom.QualFailed
			act.State = dom.ActDraft // remains open for a re-run after a fix
		}
		if err := u.activations.Update(ctx, act); err != nil {
			return err
		}
		out = act
		return u.emit(ctx, "ConnectorQualificationRecorded", act.ActivationID, map[string]string{
			"connector_id": act.ConnectorID,
			"tenant_id":    act.TenantID,
			"status":       act.QualificationStatus,
			"suite":        suite,
			"digest":       digest,
			"recorded_by":  recordedBy,
			"override":     act.QualificationOverride,
		})
	})
	return out, err
}

// Approve records a stage 3/4/5 decision.
func (u *usecase) Approve(ctx context.Context, activationID, role, approver, decision, note string) (*dom.Activation, error) {
	if err := dom.ValidateApprovalRole(role); err != nil {
		return nil, err
	}
	if decision != "APPROVED" && decision != "REJECTED" {
		return nil, ErrInvalidDecision
	}

	var out *dom.Activation
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		act, err := u.activations.GetByID(ctx, activationID)
		if err != nil {
			return err
		}
		if act == nil {
			return dom.ErrActivationNotFound
		}
		if act.State == dom.ActActivated || act.State == dom.ActRejected || act.State == dom.ActWithdrawn {
			return dom.ErrAlreadyActivated
		}
		// The maker cannot self-approve a stage either — §10's intent is
		// independent review, not a form the same person fills in twice.
		override := soloOverride(ctx)
		if override == "" && equalFold(approver, act.MakerIdentity) {
			return dom.ErrMakerCannotCheck
		}
		// Approvers sign off the qualification evidence, so there must be some.
		if act.QualificationStatus != dom.QualPassed {
			return dom.ErrQualificationNeeded
		}
		if err := act.CanRecordApproval(role, approver, override != ""); err != nil {
			return err
		}
		// The reason is kept only when a rule was actually lifted, so an
		// independent signature never reads as an override.
		used := ""
		if override != "" && (equalFold(approver, act.MakerIdentity) || act.CanRecordApproval(role, approver, false) != nil) {
			used = override
		}

		if err := u.activations.AddApproval(ctx, &dom.Approval{
			ActivationID:     activationID,
			TenantID:         act.TenantID,
			ApprovalRole:     role,
			ApproverIdentity: approver,
			Decision:         decision,
			Note:             note,
			Override:         used,
			DecidedAt:        time.Now().UTC(),
		}); err != nil {
			return err
		}

		// Re-read so ApprovalsComplete reflects the decision just recorded.
		act, err = u.activations.GetByID(ctx, activationID)
		if err != nil {
			return err
		}
		required, err := u.requiredFor(ctx, act.ConnectorID)
		if err != nil {
			return err
		}
		if decision == "REJECTED" {
			act.State = dom.ActRejected
			act.RejectReason = fmt.Sprintf("%s rejected: %s", role, note)
		} else if act.CanActivate(required) == nil {
			act.ApprovalsComplete = true
			act.State = dom.ActApproved
		}
		if err := u.activations.Update(ctx, act); err != nil {
			return err
		}
		out = act
		return u.emit(ctx, "ConnectorActivationApprovalRecorded", activationID, map[string]string{
			"connector_id": act.ConnectorID,
			"tenant_id":    act.TenantID,
			"role":         role,
			"approver":     approver,
			"decision":     decision,
			"override":     used,
		})
	})
	return out, err
}

// Activate is stage 6, the checker. This is the only path that flips a connector
// to ACTIVE, and it enforces every §10 condition before doing so.
func (u *usecase) Activate(ctx context.Context, activationID, checker string) (*dom.Activation, error) {
	var out *dom.Activation
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		act, err := u.activations.GetByID(ctx, activationID)
		if err != nil {
			return err
		}
		if act == nil {
			return dom.ErrActivationNotFound
		}
		// Identity rule first: it is the control most likely to be probed, and a
		// clear refusal is more useful than "approvals incomplete".
		override := soloOverride(ctx)
		act.CheckerOverride = ""
		if err := act.AssertChecker(checker); err != nil {
			if override == "" || checker == "" {
				return err
			}
			act.CheckerOverride = override
		}
		required, err := u.requiredFor(ctx, act.ConnectorID)
		if err != nil {
			return err
		}
		if err := act.CanActivate(required); err != nil {
			return err
		}

		// A production activation re-checks the §4.1 topology here, not only when
		// the request was opened: it can have been edited since.
		if act.Environment == dom.EnvProduction {
			conn, err := u.connectors.GetByID(ctx, act.ConnectorID)
			if err != nil {
				return err
			}
			if conn == nil {
				return ErrConnectorNotFound
			}
			if err := assertTopologyComplete(conn); err != nil {
				return err
			}
		}

		now := time.Now().UTC()
		act.CheckerIdentity = checker
		act.CheckedAt = &now
		act.State = dom.ActActivated
		act.ApprovalsComplete = true
		if err := u.activations.Update(ctx, act); err != nil {
			return err
		}

		// A SANDBOX request opens the connector for UAT and nothing more. It used
		// to certify and activate the connector exactly like a production request,
		// so approving a sandbox request put a connector into live service.
		//
		// MVNOC has no test environment (2026-10-21): UAT runs against production,
		// and a SANDBOX connector can only reach registered test subscribers.
		if act.Environment == dom.EnvSandbox {
			if err := u.connectorUC.OpenSandbox(ctx, act.ConnectorID); err != nil {
				return err
			}
			out = act
			// Distinct from the connector's own sandbox_opened event (emitted by
			// OpenSandbox): this one records the governed request that opened it.
			return u.emit(ctx, "ConnectorUATOpened", activationID, map[string]string{
				"connector_id": act.ConnectorID,
				"tenant_id":    act.TenantID,
				"environment":  act.Environment,
				"maker":        act.MakerIdentity,
				"checker":      checker,
				"override":     act.CheckerOverride,
			})
		}
		// The connector transition runs inside the same transaction, so a failure
		// to activate cannot leave an ACTIVATED request pointing at a DRAFT
		// connector.
		// Certify first. The connector sits in DRAFT until this point, and
		// Activate() only accepts CERTIFIED or SUSPENDED — so this flow, having
		// checked every §10 condition and taken a second identity's approval, is
		// what issues the certification that makes activation possible.
		//
		// The direct POST /v1/connectors/{id}/activate route cannot reach
		// CERTIFIED, which is what stops it skipping these gates. That route
		// previously took a DRAFT connector straight to ACTIVE while this function
		// documented itself as the only path that could.
		if err := u.connectorUC.CertifyConnector(ctx, act.ConnectorID, checker); err != nil {
			return err
		}
		if err := u.connectorUC.ActivateConnector(ctx, act.ConnectorID); err != nil {
			return err
		}
		out = act
		return u.emit(ctx, "ConnectorActivated", activationID, map[string]string{
			"connector_id": act.ConnectorID,
			"tenant_id":    act.TenantID,
			"environment":  act.Environment,
			"maker":        act.MakerIdentity,
			"checker":      checker,
			"override":     act.CheckerOverride,
		})
	})
	return out, err
}

// Withdraw closes an open request. Any identity with write scope may do it —
// the maker abandoning it, or ops clearing a stuck one — and the reason is kept.
func (u *usecase) Withdraw(ctx context.Context, activationID, actor, reason string) (*dom.Activation, error) {
	if strings.TrimSpace(reason) == "" {
		return nil, ErrWithdrawReason
	}
	var out *dom.Activation
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		act, err := u.activations.GetByID(ctx, activationID)
		if err != nil {
			return err
		}
		if act == nil {
			return dom.ErrActivationNotFound
		}
		if act.State == dom.ActActivated || act.State == dom.ActRejected || act.State == dom.ActWithdrawn {
			return dom.ErrAlreadyActivated
		}
		act.State = dom.ActWithdrawn
		act.RejectReason = "withdrawn by " + actor + ": " + reason
		if err := u.activations.Update(ctx, act); err != nil {
			return err
		}
		out = act
		return u.emit(ctx, "ConnectorActivationWithdrawn", activationID, map[string]string{
			"connector_id": act.ConnectorID, "tenant_id": act.TenantID,
			"environment": act.Environment, "actor": actor, "reason": reason,
		})
	})
	return out, err
}

func (u *usecase) GetActivation(ctx context.Context, activationID string) (*dom.Activation, error) {
	return u.activations.GetByID(ctx, activationID)
}

func (u *usecase) ListActivations(ctx context.Context, connectorID string) ([]dom.Activation, error) {
	return u.activations.ListByConnector(ctx, connectorID)
}

func (u *usecase) RequiredApprovals(ctx context.Context, connectorID string) ([]string, error) {
	return u.requiredFor(ctx, connectorID)
}

func (u *usecase) requiredFor(ctx context.Context, connectorID string) ([]string, error) {
	conn, err := u.connectors.GetByID(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, ErrConnectorNotFound
	}
	// Any connector handling identity or customer data is treated as touching
	// personal data for approval purposes; erring toward requiring Privacy is the
	// safe direction.
	handlesPersonalData := conn.ConnectorType == "KYC_VENDOR" ||
		conn.ConnectorType == "CRM" ||
		conn.ConnectorType == "ANALYTICS"
	return dom.RequiredApprovals(
		conn.ConnectorType, conn.TenancyMode, conn.FundsFlowMode,
		conn.RevenuePresentation, handlesPersonalData,
	), nil
}

// assertTopologyComplete enforces §4.1 before a production activation request.
func assertTopologyComplete(c *connector.Connector) error {
	if c.TenancyMode == "" || c.FundsFlowMode == "" || c.MerchantOrPayeeRole == "" ||
		c.RegulatedRole == "" || c.DataProcessingRole == "" ||
		c.RevenuePresentation == "" || c.ArrangementVersion == "" {
		return ErrTopologyIncomplete
	}
	// §4.3: UNDER_REVIEW is fail-closed for a launch arrangement Zoiko intends to
	// resell or margin, which is precisely the ZOIKO_MANAGED case.
	if c.RevenuePresentation == "UNDER_REVIEW" && c.TenancyMode == "ZOIKO_MANAGED" {
		return ErrRevenueUnderReview
	}
	return nil
}

// emit writes an evidence event to the outbox in the same transaction as the
// state change (§14 + P0-4).
//
// Event names here are PROVISIONAL. §14 requires the final names and payloads be
// registered in the v3.0 Event Catalog; they are collected in one place so that
// registration is a rename in this function rather than a hunt across the package.
func (u *usecase) emit(ctx context.Context, eventType, aggregateID string, fields map[string]string) error {
	event := make(map[string]string, len(fields)+1)
	for k, v := range fields {
		event[k] = v
	}
	event["timestamp"] = time.Now().UTC().Format(time.RFC3339)
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}

	return u.outboxRepo.Create(ctx, &outbox.Outbox{
		AggregateType: "ConnectorOnboarding",
		AggregateID:   aggregateID,
		EventType:     eventType,
		PayloadJSON:   string(payload),
		Status:        "PENDING",
	})
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}
