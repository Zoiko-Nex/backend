package connector

import (
	"errors"
	"time"
)

// Domain errors
var (
	ErrInvalidConnectorState = errors.New("invalid connector state transition")
	ErrVaultPathRequired     = errors.New("vault credential path is required — never store credentials in the database")
	ErrInvalidConnectorType  = errors.New("unsupported connector type")
	ErrInvalidAuthType       = errors.New("unsupported auth type")
)

// Connector lifecycle states (maps directly to DB CHECK constraint)
const (
	StatusDraft     = "DRAFT"
	StatusActive    = "ACTIVE"
	StatusSuspended = "SUSPENDED"
	StatusRetired   = "RETIRED"
)

var validConnectorTypes = map[string]bool{
	"TAX_PROVIDER": true, "PAYMENT_GATEWAY": true, "MOBILE_MONEY": true,
	"ILD_CARRIER": true, "ESIM_RSP": true, "KYC_VENDOR": true,
	"ROAMING_CLEARING": true, "DEVICE_PROTECTION": true, "CRM": true,
	"ERP": true, "ANALYTICS": true,
}

var validAuthTypes = map[string]bool{
	"OAUTH2_CLIENT_CREDENTIALS": true,
	"API_KEY":                   true,
	"MTLS":                      true,
	"HMAC":                      true,
}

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

// Activate transitions a connector from DRAFT or SUSPENDED to ACTIVE.
func (c *Connector) Activate() (*ConnectorEvent, error) {
	if c.Status != StatusDraft && c.Status != StatusSuspended {
		return nil, ErrInvalidConnectorState
	}
	c.Status = StatusActive
	c.UpdatedAt = time.Now().UTC()
	return &ConnectorEvent{
		ConnectorID: c.ConnectorID,
		TenantID:    c.TenantID,
		EventType:   "ConnectorActivated",
		Timestamp:   c.UpdatedAt,
	}, nil
}

// Suspend transitions an ACTIVE connector to SUSPENDED.
func (c *Connector) Suspend(reason string) (*ConnectorEvent, error) {
	if c.Status != StatusActive {
		return nil, ErrInvalidConnectorState
	}
	c.Status = StatusSuspended
	c.UpdatedAt = time.Now().UTC()
	return &ConnectorEvent{
		ConnectorID: c.ConnectorID,
		TenantID:    c.TenantID,
		EventType:   "ConnectorSuspended",
		Reason:      reason,
		Timestamp:   c.UpdatedAt,
	}, nil
}

// Retire permanently decommissions a SUSPENDED connector.
func (c *Connector) Retire() (*ConnectorEvent, error) {
	if c.Status != StatusSuspended {
		return nil, ErrInvalidConnectorState
	}
	c.Status = StatusRetired
	c.UpdatedAt = time.Now().UTC()
	return &ConnectorEvent{
		ConnectorID: c.ConnectorID,
		TenantID:    c.TenantID,
		EventType:   "ConnectorRetired",
		Timestamp:   c.UpdatedAt,
	}, nil
}
