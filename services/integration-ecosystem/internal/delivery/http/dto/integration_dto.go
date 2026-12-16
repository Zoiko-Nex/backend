package dto

import "time"

type ConnectorResponse struct {
	ConnectorID         string `json:"connector_id"`
	ConnectorName       string `json:"connector_name"`
	ConnectorType       string `json:"connector_type"`
	ProviderName        string `json:"provider_name"`
	Status              string `json:"status"`
	BaseURL             string `json:"base_url,omitempty"`
	AuthType            string `json:"auth_type"`
	TenancyMode         string `json:"tenancy_mode,omitempty"`
	ContractingEntity   string `json:"contracting_entity,omitempty"`
	CredentialScope     string `json:"credential_scope,omitempty"`
	FundsFlowMode       string `json:"funds_flow_mode,omitempty"`
	MerchantOrPayeeRole string `json:"merchant_or_payee_role,omitempty"`
	RegulatedRole       string `json:"regulated_role,omitempty"`
	DataProcessingRole  string `json:"data_processing_role,omitempty"`
	RevenuePresentation string `json:"revenue_presentation,omitempty"`
	ArrangementVersion  string `json:"arrangement_version,omitempty"`
	// Fields the console needs and previously had to invent defaults for.
	// tenant_id and brand_id are deliberately absent (ZN-ADR-018).
	ScopeType string `json:"scope_type"`
	UATMode   string `json:"uat_mode"`
	// SuspendedFrom is the state resuming returns to; only while SUSPENDED.
	SuspendedFrom      string     `json:"suspended_from,omitempty"`
	APIVersion         string     `json:"api_version,omitempty"`
	TimeoutMs          int        `json:"timeout_ms"`
	RateLimitPerMinute int        `json:"rate_limit_per_minute,omitempty"`
	CertifiedAt        *time.Time `json:"certified_at,omitempty"`
	CertifiedBy        string     `json:"certified_by,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

type DLQRecordResponse struct {
	DLQID         string    `json:"dlq_id"`
	ConnectorID   string    `json:"connector_id"`
	EventType     string    `json:"event_type"`
	PayloadJSON   string    `json:"payload_json"`
	FailureReason string    `json:"failure_reason"`
	RetryCount    int       `json:"retry_count"`
	Status        string    `json:"status"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}
