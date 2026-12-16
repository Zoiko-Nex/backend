package connector

import (
	"context"
	"time"
)

// RetryPolicy configures backoff behaviour for failed outbound calls.
type RetryPolicy struct {
	MaxAttempts    int    `json:"max_attempts"`
	BackoffSeconds int    `json:"backoff_seconds"`
	BackoffType    string `json:"backoff_type"` // FIXED | EXPONENTIAL
}

// Connector is the aggregate root for the Connector Registry bounded context.
// Credentials are NEVER stored here — only the path to the secret in HashiCorp Vault.
type Connector struct {
	ConnectorID            string       `json:"connector_id"`
	TenantID               string       `json:"tenant_id"`
	BrandID                string       `json:"brand_id"`
	DataResidencyRegion    string       `json:"data_residency_region"`
	ConnectorName          string       `json:"connector_name"`
	ConnectorType          string       `json:"connector_type"`
	ProviderName           string       `json:"provider_name"`
	Status                 string       `json:"status"`
	BaseURL                string       `json:"base_url,omitempty"`
	APIVersion             string       `json:"api_version,omitempty"`
	AuthType               string       `json:"auth_type"`
	VaultCredentialPath    string       `json:"vault_credential_path"`
	SandboxVaultPath       string       `json:"sandbox_vault_path,omitempty"`
	RateLimitPerMinute     int          `json:"rate_limit_per_minute,omitempty"`
	TimeoutMs              int          `json:"timeout_ms"`
	RetryPolicy            *RetryPolicy `json:"retry_policy,omitempty"`
	HealthCheckURL         string       `json:"health_check_url,omitempty"`
	WebhookSecretVaultPath string       `json:"webhook_secret_vault_path,omitempty"`
	ContractVersion        string       `json:"contract_version,omitempty"`

	// ─── INT-LCM-001 / INT-ARC-015 ─────────────────────────────────────────────
	// ScopeType declares whether this connector is PLATFORM, PARTNER or TENANT
	// scoped. TENANT is the default and the safe one: shared infrastructure is
	// declared, never inferred, and INT-ARC-016 means a shared scope still
	// carries no cross-tenant data authority on its own.
	ScopeType string `json:"scope_type,omitempty"`
	// UATMode is how UAT runs before ACTIVE (ZN-INT-IDD-001 §15):
	// PROVIDER_SANDBOX, or PRODUCTION_TEST_SUBSCRIBERS where the provider has no
	// sandbox and UAT is production confined to registered test subscribers.
	UATMode string `json:"uat_mode,omitempty"`
	// SuspendedFrom is the state to return to on resume; empty unless SUSPENDED.
	SuspendedFrom string `json:"suspended_from,omitempty"`
	// CertifiedAt is INT-LCM-004 evidence that the applicable G1-G8 gates passed.
	// Nil means the connector has never been certified and cannot be activated.
	CertifiedAt *time.Time `json:"certified_at,omitempty"`
	CertifiedBy string     `json:"certified_by,omitempty"`

	// ─── ED-2026-08 §4.1 provider tenancy and commercial / regulatory topology ──
	// tenancy_mode is carried as DATA, never as branching. Critically, AC-11: it is
	// NOT a proxy for legal entity, funds flow, merchant status, processing role or
	// revenue presentation — each of those is separately governed and versioned, so
	// none of them may be derived from tenancy_mode.
	TenancyMode         string `json:"tenancy_mode,omitempty"`
	ContractingEntity   string `json:"contracting_entity,omitempty"`
	CredentialScope     string `json:"credential_scope,omitempty"`
	FundsFlowMode       string `json:"funds_flow_mode,omitempty"`
	MerchantOrPayeeRole string `json:"merchant_or_payee_role,omitempty"`
	RegulatedRole       string `json:"regulated_role,omitempty"`
	DataProcessingRole  string `json:"data_processing_role,omitempty"`
	RevenuePresentation string `json:"revenue_presentation,omitempty"`
	ArrangementVersion  string `json:"arrangement_version,omitempty"`

	EvidenceID    string    `json:"evidence_id,omitempty"`
	CorrelationID string    `json:"correlation_id,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	Version       int       `json:"version"`
}

// ConnectorRepository is the persistence contract for the Connector aggregate.
type ConnectorRepository interface {
	Create(ctx context.Context, c *Connector) error
	GetByID(ctx context.Context, id string) (*Connector, error)
	ListByTenant(ctx context.Context, tenantID, connectorType, status string) ([]Connector, error)
	Update(ctx context.Context, c *Connector) error
}
