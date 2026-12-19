package connector

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Domain errors
var (
	ErrInvalidConnectorState = errors.New("invalid connector state transition")
	ErrVaultPathRequired     = errors.New("vault credential path is required — never store credentials in the database")
	ErrInvalidConnectorType  = errors.New("unsupported connector type")
	ErrInvalidAuthType       = errors.New("unsupported auth type")

	// Callable-configuration errors (see ApplyCallableConfig).
	ErrInvalidBaseURL     = errors.New("base_url must be an absolute http(s) URL with a host and no embedded credentials")
	ErrTimeoutOutOfRange  = errors.New("timeout_ms must be between 1000 and 50000")
	ErrTimeoutUnchanged   = errors.New("the time limit already has this value")
	ErrResumeFirst        = errors.New("this connector was suspended before it went live; resume it, which returns it to the state it was suspended from")
	ErrTimeoutTooLarge    = errors.New("timeout_ms must not exceed 120000 (2 minutes)")
	ErrNegativeRateLimit  = errors.New("rate_limit_per_minute must not be negative")
	ErrTooManyRetries     = errors.New("retry_policy.max_attempts must not exceed 10")
	ErrInvalidBackoffType = errors.New("retry_policy.backoff_type must be FIXED or EXPONENTIAL")
)

// Connector lifecycle states (INT-LCM-001, maps directly to the DB CHECK
// constraint):
//
//	DRAFT → CONTRACTED → SANDBOX → CERTIFIED → ACTIVE ↔ SUSPENDED
//	                                         → DECOMMISSIONING → ARCHIVED
//
// Only ACTIVE processes production traffic, and ACTIVE is reachable only from
// CERTIFIED or SUSPENDED. The four states before it are where certification
// happens; without them Activate() went straight from DRAFT, which is what let
// the §11 gates be skipped.
const (
	StatusDraft      = "DRAFT"
	StatusContracted = "CONTRACTED"
	StatusSandbox    = "SANDBOX"
	StatusCertified  = "CERTIFIED"
	StatusActive     = "ACTIVE"
	StatusSuspended  = "SUSPENDED"
	// StatusDecommissioning is INT-LCM-007: traffic disabled and obligations
	// being settled, but the connector is not yet archived.
	StatusDecommissioning = "DECOMMISSIONING"
	StatusArchived        = "ARCHIVED"
	// StatusRetired predates this lifecycle. Rows still carry it and it is
	// terminal exactly as ARCHIVED is; new decommissioning uses the names above.
	StatusRetired = "RETIRED"
)

// ErrNotCertified is the refusal that makes INT-LCM-004 real: a connector
// cannot process production traffic until the applicable G1-G8 gates have
// passed.
var ErrNotCertified = errors.New("connector is not certified: only the governed activation flow can certify it, and only a CERTIFIED or SUSPENDED connector can be activated (INT-LCM-004)")

// The connector vocabularies below are the single source of truth for both
// validation and the console's option lists (GET /v1/connector-vocabulary).

// ConnectorTypeSFTP is a provider file server reached over SFTP.
const ConnectorTypeSFTP = "MFT_SFTP"

var connectorTypes = []string{
	"TAX_PROVIDER", "PAYMENT_GATEWAY", "MOBILE_MONEY",
	"ILD_CARRIER", "ESIM_RSP", "KYC_VENDOR",
	"ROAMING_CLEARING", "DEVICE_PROTECTION", "CRM",
	"ERP", "ANALYTICS",
	// An MVNE / MVNO-enablement platform: the southbound provider that activates
	// a SIM, ports a number and reports usage. Distinct from ESIM_RSP, which is
	// only the profile-download subset of what such a platform does.
	"MVNE_PLATFORM",
	// A fixed-access wholesale platform (e.g. BT Wholesale): availability,
	// ordering, appointing, fault and cease for fixed broadband lines. One type
	// per platform, operations told apart by the capability matrix (migration
	// 000027). Must match connectors_connector_type_check.
	"FIXED_BROADBAND",
	// A provider file server reached over SFTP (migration 000036): MVNO-C
	// delivers SIM inventory files this way. Must match
	// connectors_connector_type_check.
	"MFT_SFTP",
}

var authTypes = []string{
	"OAUTH2_CLIENT_CREDENTIALS",
	"API_KEY",
	"MTLS",
	"HMAC",
	// A username and password exchanged for a short-lived bearer token. Recorded
	// as its own mechanism rather than folded into one of the above: it is not
	// OAuth 2.0 (no token endpoint, no grant_type, no scope), and it is not an
	// API key either, because an API key does not expire on a timer — which is
	// the entire reason a refresher has to exist. INT-SEC-002 wants a
	// provider-forced constraint recorded, not disguised.
	"JWT_PASSWORD_GRANT",
	// A username and password for an SSH login (SFTP file connectors). The
	// server's host key is pinned in the provider catalogue (migration 000036).
	"SSH_PASSWORD",
}

var (
	validConnectorTypes = setOf(connectorTypes)
	validAuthTypes      = setOf(authTypes)
)

func setOf(values []string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, v := range values {
		out[v] = true
	}
	return out
}

// ConnectorTypes lists the accepted connector_type values.
func ConnectorTypes() []string { return slices.Clone(connectorTypes) }

// AuthTypes lists the accepted auth_type values.
func AuthTypes() []string { return slices.Clone(authTypes) }

// ConnectorEvent carries the domain event emitted on every state transition.
type ConnectorEvent struct {
	ConnectorID string    `json:"connector_id"`
	TenantID    string    `json:"tenant_id"`
	EventType   string    `json:"event_type"`
	Reason      string    `json:"reason,omitempty"`
	Timestamp   time.Time `json:"timestamp"`
}

// Validate checks structural invariants before any persistence operation.
func (c *Connector) Validate() error {
	if c.ConnectorID == "" {
		return errors.New("connector ID is required")
	}
	if c.TenantID == "" {
		return errors.New("tenant ID is required")
	}
	if c.ConnectorName == "" {
		return errors.New("connector name is required")
	}
	if c.ProviderName == "" {
		return errors.New("provider name is required")
	}
	if !validConnectorTypes[c.ConnectorType] {
		return ErrInvalidConnectorType
	}
	if !validAuthTypes[c.AuthType] {
		return ErrInvalidAuthType
	}
	if c.VaultCredentialPath == "" {
		return ErrVaultPathRequired
	}
	return nil
}

// Register initialises a new Connector in DRAFT state.
func (c *Connector) Register(id, tenantID, brandID, region, name, connType, provider, authType, vaultPath string) (*ConnectorEvent, error) {
	c.ConnectorID = id
	c.TenantID = tenantID
	c.BrandID = brandID
	if region == "" {
		region = "us-east-1"
	}
	c.DataResidencyRegion = region
	c.ConnectorName = name
	c.ConnectorType = connType
	c.ProviderName = provider
	c.AuthType = authType
	c.VaultCredentialPath = vaultPath
	c.Status = StatusDraft
	c.TimeoutMs = 5000
	c.Version = 1
	c.CreatedAt = time.Now().UTC()
	c.UpdatedAt = time.Now().UTC()

	if err := c.Validate(); err != nil {
		return nil, err
	}

	return &ConnectorEvent{
		ConnectorID: c.ConnectorID,
		TenantID:    c.TenantID,
		EventType:   "ConnectorRegistered",
		Timestamp:   c.CreatedAt,
	}, nil
}

// ApplyCallableConfig sets the fields the outbound gateway needs to actually dial
// a provider.
//
// These columns existed from migration 000001 but the register endpoint never
// accepted them, so every connector was registered without a base_url and was
// therefore uncallable. Validation lives here rather than in the handler so the
// same rules apply however a connector is created.
func (c *Connector) ApplyCallableConfig(baseURL, apiVersion, healthCheckURL, contractVersion string, timeoutMs, rateLimitPerMinute int, retry *RetryPolicy) error {
	if baseURL != "" {
		u, err := url.Parse(baseURL)
		if err != nil {
			return fmt.Errorf("%w: %s", ErrInvalidBaseURL, err.Error())
		}
		if u.Host == "" {
			return ErrInvalidBaseURL
		}
		// http is permitted for a local sandbox provider; anything other than
		// http/https (file://, gopher://) is a redirection attempt, not a config.
		// An MFT_SFTP connector is the one exception: its base_url is the
		// sftp:// address of the file server, and nothing else is.
		isSFTP := strings.EqualFold(c.ConnectorType, ConnectorTypeSFTP)
		switch {
		case isSFTP && u.Scheme != "sftp":
			return fmt.Errorf("%w: an %s connector's base_url must be sftp://host:port", ErrInvalidBaseURL, ConnectorTypeSFTP)
		case !isSFTP && u.Scheme != "https" && u.Scheme != "http":
			return fmt.Errorf("%w: scheme %q is not allowed", ErrInvalidBaseURL, u.Scheme)
		}
		if u.User != nil {
			return fmt.Errorf("%w: credentials must not be embedded in base_url — use the vault path", ErrInvalidBaseURL)
		}
		c.BaseURL = baseURL
	}

	c.APIVersion = apiVersion
	c.HealthCheckURL = healthCheckURL
	c.ContractVersion = contractVersion

	if timeoutMs > 0 {
		// An unbounded provider timeout would hold a request-path goroutine (and a
		// connection) for as long as the provider cares to stall.
		if timeoutMs > 120000 {
			return ErrTimeoutTooLarge
		}
		c.TimeoutMs = timeoutMs
	}
	if rateLimitPerMinute < 0 {
		return ErrNegativeRateLimit
	}
	c.RateLimitPerMinute = rateLimitPerMinute

	if retry != nil {
		if retry.MaxAttempts < 1 {
			retry.MaxAttempts = 1
		}
		if retry.MaxAttempts > 10 {
			return ErrTooManyRetries
		}
		if retry.BackoffType == "" {
			retry.BackoffType = "EXPONENTIAL"
		}
		if retry.BackoffType != "FIXED" && retry.BackoffType != "EXPONENTIAL" {
			return ErrInvalidBackoffType
		}
		c.RetryPolicy = retry
	}
	return nil
}

// Valid values for the ED-2026-08 §4.1 topology attributes.
var (
	tenancyModes         = []string{"ZOIKO_MANAGED", "TENANT_MANAGED", "PROVIDER_SUBACCOUNT"}
	revenuePresentations = []string{"GROSS", "NET", "N-A", "UNDER_REVIEW"}
	credentialScopes     = []string{"PLATFORM", "TENANT", "PROVIDER_SUBACCOUNT"}
	processingRoles      = []string{"CONTROLLER", "PROCESSOR", "SUBPROCESSOR", "INDEPENDENT_CONTROLLER"}
	payeeRoles           = []string{"TENANT", "ZOIKO", "PROVIDER", "N-A"}

	validTenancyModes         = setOf(tenancyModes)
	validRevenuePresentations = setOf(revenuePresentations)
	validCredentialScopes     = setOf(credentialScopes)
	validProcessingRoles      = setOf(processingRoles)
	validPayeeRoles           = setOf(payeeRoles)
)

// TenancyModes lists the accepted tenancy_mode values.
func TenancyModes() []string { return slices.Clone(tenancyModes) }

// RevenuePresentations lists the accepted revenue_presentation values.
func RevenuePresentations() []string { return slices.Clone(revenuePresentations) }

// CredentialScopes lists the accepted credential_scope values.
func CredentialScopes() []string { return slices.Clone(credentialScopes) }

// DataProcessingRoles lists the accepted data_processing_role values.
func DataProcessingRoles() []string { return slices.Clone(processingRoles) }

// MerchantOrPayeeRoles lists the accepted merchant_or_payee_role values.
func MerchantOrPayeeRoles() []string { return slices.Clone(payeeRoles) }

var (
	ErrInvalidTenancyMode     = errors.New("tenancy_mode must be ZOIKO_MANAGED, TENANT_MANAGED or PROVIDER_SUBACCOUNT")
	ErrInvalidRevenuePresent  = errors.New("revenue_presentation must be GROSS, NET, N-A or UNDER_REVIEW")
	ErrInvalidCredentialScope = errors.New("credential_scope must be PLATFORM, TENANT or PROVIDER_SUBACCOUNT")
	ErrInvalidProcessingRole  = errors.New("data_processing_role must be CONTROLLER, PROCESSOR, SUBPROCESSOR or INDEPENDENT_CONTROLLER")
	ErrInvalidPayeeRole       = errors.New("merchant_or_payee_role must be TENANT, ZOIKO, PROVIDER or N-A")
	// ErrTopologyTooLong: the free-text fields are bounded by their columns
	// (migration 000007). Checked here so a long value is a clear 422, not a
	// database error reported as 500.
	ErrTopologyTooLong      = errors.New("too long: contracting_entity up to 255 characters, funds_flow_mode 50, regulated_role 120, arrangement_version 120")
	ErrPooledTenantReceipts = errors.New("a payment connector may not be ZOIKO_MANAGED with Zoiko as merchant/payee, because tenant payments would be pooled in a Zoiko account; make the tenant or the provider the payee") // ED-2026-08 §4.2
)

// ApplyTopology sets the §4.1 commercial and regulatory attributes.
//
// These are deliberately independent inputs, not derived from one another (AC-11).
// The one cross-field rule enforced here is §4.2's: a payment connector must not
// end up with Zoiko as merchant/payee under a Zoiko-managed credential, because
// that is how a platform accidentally starts pooling tenant receipts and acquires
// a payment-facilitator posture without anyone deciding to.
func (c *Connector) ApplyTopology(tenancyMode, contractingEntity, credentialScope, fundsFlowMode,
	merchantOrPayeeRole, regulatedRole, dataProcessingRole, revenuePresentation, arrangementVersion string) error {

	// Checked first, so a refused call changes nothing.
	for _, f := range []struct {
		v   string
		max int
	}{{contractingEntity, 255}, {fundsFlowMode, 50}, {regulatedRole, 120}, {arrangementVersion, 120}} {
		if utf8.RuneCountInString(strings.TrimSpace(f.v)) > f.max {
			return ErrTopologyTooLong
		}
	}

	norm := func(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

	if v := norm(tenancyMode); v != "" {
		if !validTenancyModes[v] {
			return ErrInvalidTenancyMode
		}
		c.TenancyMode = v
	}
	if v := norm(credentialScope); v != "" {
		if !validCredentialScopes[v] {
			return ErrInvalidCredentialScope
		}
		c.CredentialScope = v
	}
	if v := norm(merchantOrPayeeRole); v != "" {
		if !validPayeeRoles[v] {
			return ErrInvalidPayeeRole
		}
		c.MerchantOrPayeeRole = v
	}
	if v := norm(dataProcessingRole); v != "" {
		if !validProcessingRoles[v] {
			return ErrInvalidProcessingRole
		}
		c.DataProcessingRole = v
	}
	if v := norm(revenuePresentation); v != "" {
		if !validRevenuePresentations[v] {
			return ErrInvalidRevenuePresent
		}
		c.RevenuePresentation = v
	}

	// Free text, but classified by Legal/Compliance rather than by this service —
	// so it is stored as given and never inferred.
	if s := strings.TrimSpace(contractingEntity); s != "" {
		c.ContractingEntity = s
	}
	if s := strings.TrimSpace(fundsFlowMode); s != "" {
		c.FundsFlowMode = s
	}
	if s := strings.TrimSpace(regulatedRole); s != "" {
		c.RegulatedRole = s
	}
	if s := strings.TrimSpace(arrangementVersion); s != "" {
		c.ArrangementVersion = s
	}

	isPaymentLike := c.ConnectorType == "PAYMENT_GATEWAY" || c.ConnectorType == "MOBILE_MONEY"
	if isPaymentLike && c.TenancyMode == "ZOIKO_MANAGED" && c.MerchantOrPayeeRole == "ZOIKO" {
		return ErrPooledTenantReceipts
	}
	return nil
}

// Contract records that a partner agreement is in place (DRAFT → CONTRACTED).
func (c *Connector) Contract() (*ConnectorEvent, error) {
	return c.transition(StatusContracted, "ConnectorContracted", StatusDraft)
}

// EnterSandbox opens sandbox testing (CONTRACTED → SANDBOX).
func (c *Connector) EnterSandbox() (*ConnectorEvent, error) {
	return c.transition(StatusSandbox, "ConnectorSandboxOpened", StatusContracted)
}

// Certify records that the applicable §11.3 gates have passed.
//
// It is deliberately reachable from DRAFT and CONTRACTED as well as SANDBOX.
// Not every interface needs a sandbox stage, and forcing one would push callers
// toward bypassing the flow rather than through it — which is the failure this
// whole change is fixing. What it is NOT reachable from is ACTIVE: certifying
// something already live would let a caller re-stamp a connector without any
// gate running.
func (c *Connector) Certify(certifiedBy string) (*ConnectorEvent, error) {
	event, err := c.transition(StatusCertified, "ConnectorCertified",
		StatusDraft, StatusContracted, StatusSandbox)
	if err != nil {
		return nil, err
	}
	c.CertifiedBy = certifiedBy
	certifiedAt := c.UpdatedAt
	c.CertifiedAt = &certifiedAt
	return event, nil
}

// Activate transitions a connector to ACTIVE.
//
// It previously accepted DRAFT, so POST /v1/connectors/{id}/activate — which
// carried no scope — could take an uncertified connector live and skip the
// activation-request, qualification and maker-checker approval flow entirely.
// The onboarding use case even documented itself as "the only path that flips a
// connector to ACTIVE"; it was not.
//
// Now only CERTIFIED (first activation) and SUSPENDED (resumption) are accepted,
// and Certify is called by the approval flow.
func (c *Connector) Activate() (*ConnectorEvent, error) {
	if c.Status == StatusDraft || c.Status == StatusContracted || c.Status == StatusSandbox {
		return nil, ErrNotCertified
	}
	// Suspended from UAT or certification: going straight to ACTIVE would skip
	// the approvals that were still outstanding.
	if c.Status == StatusSuspended && c.suspendedFrom() != StatusActive {
		return nil, ErrResumeFirst
	}
	event, err := c.transition(StatusActive, "ConnectorActivated", StatusCertified, StatusSuspended)
	if err == nil {
		c.SuspendedFrom = ""
	}
	return event, err
}

// suspendedFrom is the state a SUSPENDED connector returns to. Rows suspended
// before migration 000034 carry no value; only ACTIVE could be suspended then.
func (c *Connector) suspendedFrom() string {
	if c.SuspendedFrom == "" {
		return StatusActive
	}
	return c.SuspendedFrom
}

// Resume ends a suspension by returning the connector to the state it was
// suspended from, never further along the lifecycle.
func (c *Connector) Resume() (*ConnectorEvent, error) {
	event, err := c.transition(c.suspendedFrom(), "ConnectorResumed", StatusSuspended)
	if err != nil {
		return nil, err
	}
	c.SuspendedFrom = ""
	return event, nil
}

// SetTimeout changes how long one provider call may take. The upper bound keeps
// a call inside the 60 s that the reverse proxy waits for an answer.
func (c *Connector) SetTimeout(ms int) error {
	if ms < 1000 || ms > 50000 {
		return ErrTimeoutOutOfRange
	}
	switch c.Status {
	case StatusDecommissioning, StatusArchived, StatusRetired:
		return ErrInvalidConnectorState
	}
	if ms == c.TimeoutMs {
		return ErrTimeoutUnchanged
	}
	c.TimeoutMs = ms
	c.UpdatedAt = time.Now().UTC()
	return nil
}

// BeginDecommissioning starts INT-LCM-007 wind-down. Traffic stops here; the
// obligations it lists — credential revocation, outstanding settlement, privacy
// disposition, ExternalIdentifier tombstoning — are settled before Archive.
func (c *Connector) BeginDecommissioning(reason string) (*ConnectorEvent, error) {
	event, err := c.transition(StatusDecommissioning, "ConnectorDecommissioning",
		StatusActive, StatusSuspended, StatusCertified)
	if err != nil {
		return nil, err
	}
	event.Reason = reason
	return event, nil
}

// Archive closes decommissioning. INT-LCM-008: this is a terminal state, never
// a deletion — the evidence outlives the connector.
func (c *Connector) Archive() (*ConnectorEvent, error) {
	return c.transition(StatusArchived, "ConnectorArchived", StatusDecommissioning)
}

// transition applies a state change if the current state is one of `from`.
// Written once rather than per method so a new state cannot be added with a
// subtly different guard — which is how Activate came to accept DRAFT.
func (c *Connector) transition(to, eventType string, from ...string) (*ConnectorEvent, error) {
	permitted := false
	for _, state := range from {
		if c.Status == state {
			permitted = true
			break
		}
	}
	if !permitted {
		return nil, ErrInvalidConnectorState
	}

	c.Status = to
	c.UpdatedAt = time.Now().UTC()
	return &ConnectorEvent{
		ConnectorID: c.ConnectorID,
		TenantID:    c.TenantID,
		EventType:   eventType,
		Timestamp:   c.UpdatedAt,
	}, nil
}

// Suspend stops every call through the connector. INT-LCM-006: suspension
// preserves configuration, quarantine, audit and reconciliation state — nothing
// here discards any of it.
//
// SANDBOX is included because a provider without a sandbox (uat_mode
// PRODUCTION_TEST_SUBSCRIBERS) is called for real from that state.
func (c *Connector) Suspend(reason string) (*ConnectorEvent, error) {
	from := c.Status
	event, err := c.transition(StatusSuspended, "ConnectorSuspended", StatusActive, StatusCertified, StatusSandbox)
	if err != nil {
		return nil, err
	}
	c.SuspendedFrom = from
	event.Reason = reason
	return event, nil
}

// Retire is the pre-existing terminal transition from SUSPENDED. It is kept so
// callers and rows that already use it keep working; BeginDecommissioning and
// Archive are the INT-LCM-007 path for new work.
func (c *Connector) Retire() (*ConnectorEvent, error) {
	return c.transition(StatusRetired, "ConnectorRetired", StatusSuspended)
}
