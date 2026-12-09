package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ExtRepository backs the INT-EXT-001 entities added by migrations 000009 and
// 000010: connections and their interfaces, schema and mapping versions, SLA
// and rate-limit profiles, telecom gateways, AS2 partners, mTLS profiles and
// health snapshots.
//
// Why this exists: every handler in delivery/http/ext_handlers.go returned a
// hardcoded literal. The tables were created by the migrations and then never
// read, so the console rendered invented connections, invented gateways and an
// invented governance posture as if they were live — and the emergency kill
// switch reported success without touching anything.
//
// Every method is tenant-scoped. There is no "list everything" variant on
// purpose: a missing tenant filter here is a cross-tenant data leak, and the
// only way to be sure is for the parameter to be non-optional.
type ExtRepository struct {
	pool *pgxpool.Pool
}

func NewExtRepository(pool *pgxpool.Pool) *ExtRepository {
	return &ExtRepository{pool: pool}
}

// ─── Connections ─────────────────────────────────────────────────────────────

type Connection struct {
	ConnectionID     string     `json:"connection_id"`
	TenantID         string     `json:"tenant_id"`
	ConnectorID      string     `json:"connector_id"`
	ConnectionName   string     `json:"connection_name"`
	Environment      string     `json:"environment"`
	ConnectionMode   string     `json:"connection_mode"`
	Status           string     `json:"status"`
	EndpointURL      string     `json:"endpoint_url"`
	Region           string     `json:"region"`
	ScopeType        string     `json:"scope_type"`
	KillSwitchReason string     `json:"kill_switch_reason,omitempty"`
	KillSwitchedAt   *time.Time `json:"kill_switched_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
}

// The table (migration 000010) has no soft delete: a connection is disabled,
// never deleted, so nothing here filters on deleted_at.
func (r *ExtRepository) ListConnections(ctx context.Context, tenantID string) ([]Connection, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT connection_id::text, tenant_id::text, connector_id::text, connection_name, environment,
		       connection_mode, status, COALESCE(endpoint_url, ''), COALESCE(region, ''), scope_type,
		       COALESCE(kill_switch_reason, ''), kill_switched_at, created_at
		FROM integration.integration_connections
		WHERE tenant_id = $1::uuid
		ORDER BY created_at DESC`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list connections: %w", err)
	}
	defer rows.Close()

	out := make([]Connection, 0)
	for rows.Next() {
		var c Connection
		if err := rows.Scan(&c.ConnectionID, &c.TenantID, &c.ConnectorID, &c.ConnectionName,
			&c.Environment, &c.ConnectionMode, &c.Status, &c.EndpointURL, &c.Region, &c.ScopeType,
			&c.KillSwitchReason, &c.KillSwitchedAt, &c.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan connection: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// KillSwitchConnection disables one connection. Returns false when nothing
// matched, so the handler can answer 404 instead of reporting success for a
// connection that does not exist — the failure mode that makes an emergency
// control untrustworthy.
//
// kill_switched_at is what the inbound webhook path checks (inboundwebhook.go),
// so setting it is what actually stops traffic, not only the status. An
// already-engaged switch keeps its first time and reason: the record of when
// the connection was cut must not move on a repeat press.
func (r *ExtRepository) KillSwitchConnection(ctx context.Context, tenantID, connectionID, reason string) (bool, error) {
	tag, err := r.pool.Exec(ctx, `
		UPDATE integration.integration_connections
		SET status             = 'DISABLED',
		    kill_switch_reason = COALESCE(kill_switch_reason, $3::text),
		    kill_switched_at   = COALESCE(kill_switched_at, NOW()),
		    updated_at         = NOW()
		WHERE tenant_id = $1::uuid AND connection_id = $2::uuid`,
		tenantID, connectionID, reason)
	if err != nil {
		return false, fmt.Errorf("kill switch: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// ─── Interfaces ──────────────────────────────────────────────────────────────

type Interface struct {
	InterfaceID     string     `json:"interface_id"`
	ConnectionID    string     `json:"connection_id"`
	TenantID        string     `json:"tenant_id"`
	InterfaceName   string     `json:"interface_name"`
	Protocol        string     `json:"protocol"`
	Direction       string     `json:"direction"`
	SchemaVersionID string     `json:"schema_version_id,omitempty"`
	IDDReference    string     `json:"idd_reference,omitempty"`
	IsCertified     bool       `json:"is_certified"`
	CertifiedAt     *time.Time `json:"certified_at,omitempty"`
	Status          string     `json:"status"`
	CreatedAt       time.Time  `json:"created_at"`
}

func (r *ExtRepository) ListInterfaces(ctx context.Context, tenantID, connectionID string) ([]Interface, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT interface_id, connection_id, tenant_id, interface_name, protocol, direction,
		       COALESCE(schema_version_id::text, ''), COALESCE(idd_reference, ''),
		       is_certified, certified_at, status, created_at
		FROM integration.integration_interfaces
		WHERE tenant_id = $1::uuid AND connection_id = $2::uuid
		ORDER BY created_at DESC`, tenantID, connectionID)
	if err != nil {
		return nil, fmt.Errorf("list interfaces: %w", err)
	}
	defer rows.Close()

	out := make([]Interface, 0)
	for rows.Next() {
		var i Interface
		if err := rows.Scan(&i.InterfaceID, &i.ConnectionID, &i.TenantID, &i.InterfaceName,
			&i.Protocol, &i.Direction, &i.SchemaVersionID, &i.IDDReference,
			&i.IsCertified, &i.CertifiedAt, &i.Status, &i.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan interface: %w", err)
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// ─── Schema and mapping versions ─────────────────────────────────────────────

type SchemaVersion struct {
	SchemaVersionID   string     `json:"schema_version_id"`
	TenantID          string     `json:"tenant_id"`
	SchemaName        string     `json:"schema_name"`
	SchemaType        string     `json:"schema_type"`
	Version           string     `json:"version"`
	ContentURL        string     `json:"content_url,omitempty"`
	ContentHash       string     `json:"content_hash,omitempty"`
	CompatibilityMode string     `json:"compatibility_mode"`
	IsActive          bool       `json:"is_active"`
	DeprecatedAt      *time.Time `json:"deprecated_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
}

func (r *ExtRepository) ListSchemaVersions(ctx context.Context, tenantID string) ([]SchemaVersion, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT schema_version_id, tenant_id, schema_name, schema_type, version,
		       COALESCE(content_url, ''), COALESCE(content_hash, ''), compatibility_mode,
		       is_active, deprecated_at, created_at
		FROM integration.integration_schema_versions
		WHERE tenant_id = $1::uuid
		ORDER BY schema_name, created_at DESC`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list schema versions: %w", err)
	}
	defer rows.Close()

	out := make([]SchemaVersion, 0)
	for rows.Next() {
		var s SchemaVersion
		if err := rows.Scan(&s.SchemaVersionID, &s.TenantID, &s.SchemaName, &s.SchemaType,
			&s.Version, &s.ContentURL, &s.ContentHash, &s.CompatibilityMode,
			&s.IsActive, &s.DeprecatedAt, &s.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan schema version: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

type MappingVersion struct {
	MappingID       string    `json:"mapping_id"`
	TenantID        string    `json:"tenant_id"`
	MappingName     string    `json:"mapping_name"`
	SourceSchemaID  string    `json:"source_schema_id"`
	TargetSchemaID  string    `json:"target_schema_id"`
	Version         string    `json:"version"`
	MappingSpecURL  string    `json:"mapping_spec_url,omitempty"`
	MappingSpecHash string    `json:"mapping_spec_hash,omitempty"`
	IsRegistered    bool      `json:"is_registered"`
	IsActive        bool      `json:"is_active"`
	CreatedAt       time.Time `json:"created_at"`
}

func (r *ExtRepository) ListMappingVersions(ctx context.Context, tenantID string) ([]MappingVersion, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT mapping_id, tenant_id, mapping_name, source_schema_id, target_schema_id, version,
		       COALESCE(mapping_spec_url, ''), COALESCE(mapping_spec_hash, ''),
		       is_registered, is_active, created_at
		FROM integration.integration_mapping_versions
		WHERE tenant_id = $1::uuid
		ORDER BY mapping_name, created_at DESC`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list mapping versions: %w", err)
	}
	defer rows.Close()

	out := make([]MappingVersion, 0)
	for rows.Next() {
		var m MappingVersion
		if err := rows.Scan(&m.MappingID, &m.TenantID, &m.MappingName, &m.SourceSchemaID,
			&m.TargetSchemaID, &m.Version, &m.MappingSpecURL, &m.MappingSpecHash,
			&m.IsRegistered, &m.IsActive, &m.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan mapping version: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ─── SLA and rate-limit profiles ─────────────────────────────────────────────

type SLAProfile struct {
	SLAProfileID       string    `json:"sla_profile_id"`
	TenantID           string    `json:"tenant_id"`
	ProfileName        string    `json:"profile_name"`
	AvailabilityTarget string    `json:"availability_target"`
	RTOMinutes         int       `json:"rto_minutes"`
	RPOMinutes         int       `json:"rpo_minutes"`
	BacklogThreshold   int       `json:"backlog_threshold"`
	CreatedAt          time.Time `json:"created_at"`
}

func (r *ExtRepository) ListSLAProfiles(ctx context.Context, tenantID string) ([]SLAProfile, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT sla_profile_id, tenant_id, profile_name, availability_target::text,
		       rto_minutes, rpo_minutes, backlog_threshold, created_at
		FROM integration.integration_sla_profiles
		WHERE tenant_id = $1::uuid
		ORDER BY profile_name`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list sla profiles: %w", err)
	}
	defer rows.Close()

	out := make([]SLAProfile, 0)
	for rows.Next() {
		var s SLAProfile
		if err := rows.Scan(&s.SLAProfileID, &s.TenantID, &s.ProfileName, &s.AvailabilityTarget,
			&s.RTOMinutes, &s.RPOMinutes, &s.BacklogThreshold, &s.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan sla profile: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

type RateLimitProfile struct {
	RateProfileID     string    `json:"rate_profile_id"`
	TenantID          string    `json:"tenant_id"`
	ProfileName       string    `json:"profile_name"`
	RequestsPerMinute int       `json:"requests_per_minute"`
	RequestsPerSecond int       `json:"requests_per_second"`
	BurstAllowance    int       `json:"burst_allowance"`
	ConcurrencyLimit  int       `json:"concurrency_limit"`
	PerConnectorLimit int       `json:"per_connector_limit"`
	CreatedAt         time.Time `json:"created_at"`
}

func (r *ExtRepository) ListRateLimitProfiles(ctx context.Context, tenantID string) ([]RateLimitProfile, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT rate_profile_id, tenant_id, profile_name, requests_per_minute, requests_per_second,
		       burst_allowance, concurrency_limit, per_connector_limit, created_at
		FROM integration.integration_rate_limit_profiles
		WHERE tenant_id = $1::uuid
		ORDER BY profile_name`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list rate limit profiles: %w", err)
	}
	defer rows.Close()

	out := make([]RateLimitProfile, 0)
	for rows.Next() {
		var p RateLimitProfile
		if err := rows.Scan(&p.RateProfileID, &p.TenantID, &p.ProfileName, &p.RequestsPerMinute,
			&p.RequestsPerSecond, &p.BurstAllowance, &p.ConcurrencyLimit,
			&p.PerConnectorLimit, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan rate limit profile: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ─── Telecom gateways, AS2 partners, mTLS profiles ───────────────────────────

type TelecomGateway struct {
	GatewayID    string    `json:"gateway_id"`
	TenantID     string    `json:"tenant_id"`
	GatewayName  string    `json:"gateway_name"`
	GatewayType  string    `json:"gateway_type"`
	ProviderName string    `json:"provider_name"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"created_at"`
}

func (r *ExtRepository) ListTelecomGateways(ctx context.Context, tenantID string) ([]TelecomGateway, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT gateway_id, tenant_id, gateway_name, gateway_type,
		       COALESCE(provider_name, ''), status, created_at
		FROM integration.telecom_gateways
		WHERE tenant_id = $1::uuid
		ORDER BY gateway_name`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list telecom gateways: %w", err)
	}
	defer rows.Close()

	out := make([]TelecomGateway, 0)
	for rows.Next() {
		var g TelecomGateway
		if err := rows.Scan(&g.GatewayID, &g.TenantID, &g.GatewayName, &g.GatewayType,
			&g.ProviderName, &g.Status, &g.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan telecom gateway: %w", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// AS2Partner mirrors integration.as2_partners (migration 000010). AS2 has two
// identifiers per relationship, ours and the partner's (RFC 4130).
type AS2Partner struct {
	PartnerID          string     `json:"as2_partner_id"`
	TenantID           string     `json:"tenant_id"`
	PartnerName        string     `json:"partner_name"`
	AS2IDLocal         string     `json:"as2_id_local"`
	AS2IDRemote        string     `json:"as2_id_remote"`
	PartnerURL         string     `json:"partner_url"`
	SigningRequired    bool       `json:"signing_required"`
	EncryptionRequired bool       `json:"encryption_required"`
	MDNMode            string     `json:"mdn_mode"`
	MDNSigningRequired bool       `json:"mdn_signing_required"`
	CertSerial         string     `json:"cert_serial,omitempty"`
	CertExpiresAt      *time.Time `json:"cert_expires_at,omitempty"`
	CertAlertDays      int        `json:"cert_alert_days"`
	Status             string     `json:"status"`
	CreatedAt          time.Time  `json:"created_at"`
}

func (r *ExtRepository) ListAS2Partners(ctx context.Context, tenantID string) ([]AS2Partner, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT as2_partner_id::text, tenant_id::text, partner_name, as2_id_local, as2_id_remote,
		       partner_url, signing_required, encryption_required, mdn_mode, mdn_signing_required,
		       COALESCE(cert_serial, ''), cert_expires_at, cert_alert_days, status, created_at
		FROM integration.as2_partners
		WHERE tenant_id = $1::uuid
		ORDER BY partner_name`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list as2 partners: %w", err)
	}
	defer rows.Close()

	out := make([]AS2Partner, 0)
	for rows.Next() {
		var p AS2Partner
		if err := rows.Scan(&p.PartnerID, &p.TenantID, &p.PartnerName, &p.AS2IDLocal, &p.AS2IDRemote,
			&p.PartnerURL, &p.SigningRequired, &p.EncryptionRequired, &p.MDNMode, &p.MDNSigningRequired,
			&p.CertSerial, &p.CertExpiresAt, &p.CertAlertDays, &p.Status, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan as2 partner: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// MTLSProfile mirrors integration.mtls_profiles (migration 000010). A profile
// belongs to one connection and holds only Vault paths: certificates and keys
// never pass through this service (INT-SEC-007).
type MTLSProfile struct {
	ProfileID           string     `json:"mtls_profile_id"`
	ConnectionID        string     `json:"connection_id"`
	TenantID            string     `json:"tenant_id"`
	RiskTier            string     `json:"risk_tier"`
	ClientCertVaultPath string     `json:"client_cert_vault_path"`
	CABundleVaultPath   string     `json:"ca_bundle_vault_path"`
	ServerNameIndicator string     `json:"server_name_indicator,omitempty"`
	TLSMinVersion       string     `json:"tls_min_version"`
	CertSerial          string     `json:"cert_serial,omitempty"`
	CertExpiresAt       *time.Time `json:"cert_expires_at,omitempty"`
	RotationDueAt       *time.Time `json:"rotation_due_at,omitempty"`
	LastVerifiedAt      *time.Time `json:"last_verified_at,omitempty"`
	Status              string     `json:"status"`
	CreatedAt           time.Time  `json:"created_at"`
}

func (r *ExtRepository) ListMTLSProfiles(ctx context.Context, tenantID string) ([]MTLSProfile, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT mtls_profile_id::text, connection_id::text, tenant_id::text, risk_tier,
		       client_cert_vault_path, ca_bundle_vault_path, COALESCE(server_name_indicator, ''),
		       tls_min_version, COALESCE(cert_serial, ''), cert_expires_at, rotation_due_at,
		       last_verified_at, status, created_at
		FROM integration.mtls_profiles
		WHERE tenant_id = $1::uuid
		ORDER BY created_at DESC`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list mtls profiles: %w", err)
	}
	defer rows.Close()

	out := make([]MTLSProfile, 0)
	for rows.Next() {
		var p MTLSProfile
		if err := rows.Scan(&p.ProfileID, &p.ConnectionID, &p.TenantID, &p.RiskTier,
			&p.ClientCertVaultPath, &p.CABundleVaultPath, &p.ServerNameIndicator,
			&p.TLSMinVersion, &p.CertSerial, &p.CertExpiresAt, &p.RotationDueAt,
			&p.LastVerifiedAt, &p.Status, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan mtls profile: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ─── Health snapshots ────────────────────────────────────────────────────────

// HealthSnapshot mirrors integration.integration_health_snapshots (migration
// 000010). Percentages are returned as the database's exact decimal text, not
// a float, so 99.95 reads as 99.95.
type HealthSnapshot struct {
	SnapshotID      string     `json:"snapshot_id"`
	ConnectionID    string     `json:"connection_id"`
	TenantID        string     `json:"tenant_id"`
	HealthState     string     `json:"health_state"`
	AvailabilityPct *string    `json:"availability_pct,omitempty"`
	LatencyP95Ms    *int       `json:"latency_p95_ms,omitempty"`
	ErrorRatePct    *string    `json:"error_rate_pct,omitempty"`
	DLQDepth        int        `json:"dlq_depth"`
	LastSuccessAt   *time.Time `json:"last_success_at,omitempty"`
	LastFailureAt   *time.Time `json:"last_failure_at,omitempty"`
	FailureReason   string     `json:"failure_reason,omitempty"`
	SampledAt       time.Time  `json:"sampled_at"`
}

// GetConnectionHealth returns the most recent snapshot, or nil when the
// connection has never been probed. Nil is a real answer here — "we have never
// checked" is different from "it is healthy", and conflating them is how a dead
// integration reads as green.
func (r *ExtRepository) GetConnectionHealth(ctx context.Context, tenantID, connectionID string) (*HealthSnapshot, error) {
	var h HealthSnapshot
	err := r.pool.QueryRow(ctx, `
		SELECT snapshot_id::text, connection_id::text, tenant_id::text, health_state,
		       availability_pct::text, latency_p95_ms, error_rate_pct::text, dlq_depth,
		       last_success_at, last_failure_at, COALESCE(failure_reason, ''), sampled_at
		FROM integration.integration_health_snapshots
		WHERE tenant_id = $1::uuid AND connection_id = $2::uuid
		ORDER BY sampled_at DESC
		LIMIT 1`, tenantID, connectionID).
		Scan(&h.SnapshotID, &h.ConnectionID, &h.TenantID, &h.HealthState,
			&h.AvailabilityPct, &h.LatencyP95Ms, &h.ErrorRatePct, &h.DLQDepth,
			&h.LastSuccessAt, &h.LastFailureAt, &h.FailureReason, &h.SampledAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get connection health: %w", err)
	}
	return &h, nil
}

// ─── Managed file transfer ───────────────────────────────────────────────────

type FileProfile struct {
	ProfileID           string    `json:"profile_id"`
	TenantID            string    `json:"tenant_id"`
	PartnerID           string    `json:"partner_id,omitempty"`
	DatasetName         string    `json:"dataset_name"`
	ScopeType           string    `json:"scope_type"`
	FilePattern         string    `json:"file_pattern"`
	Format              string    `json:"format"`
	IsEncrypted         bool      `json:"is_encrypted"`
	EncryptionAlgorithm string    `json:"encryption_algorithm,omitempty"`
	MaxSizeBytes        int64     `json:"max_size_bytes"`
	CreatedAt           time.Time `json:"created_at"`
}

func (r *ExtRepository) ListFileProfiles(ctx context.Context, tenantID string) ([]FileProfile, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT profile_id, tenant_id, COALESCE(partner_id::text, ''), dataset_name, scope_type,
		       file_pattern, format, is_encrypted, COALESCE(encryption_algorithm, ''),
		       COALESCE(max_size_bytes, 0), created_at
		FROM integration.file_profiles
		WHERE tenant_id = $1::uuid
		ORDER BY dataset_name`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list file profiles: %w", err)
	}
	defer rows.Close()

	out := make([]FileProfile, 0)
	for rows.Next() {
		var p FileProfile
		if err := rows.Scan(&p.ProfileID, &p.TenantID, &p.PartnerID, &p.DatasetName, &p.ScopeType,
			&p.FilePattern, &p.Format, &p.IsEncrypted, &p.EncryptionAlgorithm,
			&p.MaxSizeBytes, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan file profile: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type FileTransfer struct {
	TransferID     string     `json:"transfer_id"`
	ProfileID      string     `json:"profile_id"`
	TenantID       string     `json:"tenant_id"`
	FileName       string     `json:"file_name"`
	FileSizeBytes  int64      `json:"file_size_bytes"`
	Status         string     `json:"status"`
	RecordCount    int        `json:"record_count"`
	ProcessedCount int        `json:"processed_count"`
	ErrorCount     int        `json:"error_count"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
	ErrorSummary   string     `json:"error_summary,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

func (r *ExtRepository) ListFileTransfers(ctx context.Context, tenantID string) ([]FileTransfer, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT transfer_id, profile_id, tenant_id, file_name, COALESCE(file_size_bytes, 0), status,
		       COALESCE(record_count, 0), COALESCE(processed_count, 0), COALESCE(error_count, 0),
		       started_at, completed_at, COALESCE(error_summary, ''), created_at
		FROM integration.file_transfers
		WHERE tenant_id = $1::uuid
		ORDER BY created_at DESC
		LIMIT 200`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list file transfers: %w", err)
	}
	defer rows.Close()

	out := make([]FileTransfer, 0)
	for rows.Next() {
		var t FileTransfer
		if err := rows.Scan(&t.TransferID, &t.ProfileID, &t.TenantID, &t.FileName, &t.FileSizeBytes,
			&t.Status, &t.RecordCount, &t.ProcessedCount, &t.ErrorCount,
			&t.StartedAt, &t.CompletedAt, &t.ErrorSummary, &t.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan file transfer: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ─── Quarantine ──────────────────────────────────────────────────────────────

type QuarantineRecord struct {
	QuarantineID  string     `json:"quarantine_id"`
	TenantID      string     `json:"tenant_id"`
	ConnectionID  string     `json:"connection_id,omitempty"`
	SourceType    string     `json:"source_type"`
	ReasonCode    string     `json:"reason_code"`
	Description   string     `json:"description,omitempty"`
	RawPayloadRef string     `json:"raw_payload_ref,omitempty"`
	CorrelationID string     `json:"correlation_id,omitempty"`
	Status        string     `json:"status"`
	ReviewedBy    string     `json:"reviewed_by,omitempty"`
	ReviewedAt    *time.Time `json:"reviewed_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

func (r *ExtRepository) ListQuarantineRecords(ctx context.Context, tenantID string) ([]QuarantineRecord, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT quarantine_id, tenant_id, COALESCE(connection_id::text, ''), source_type, reason_code,
		       COALESCE(description, ''), COALESCE(raw_payload_ref, ''), COALESCE(correlation_id, ''),
		       status, COALESCE(reviewed_by, ''), reviewed_at, created_at
		FROM integration.quarantine_records
		WHERE tenant_id = $1::uuid
		ORDER BY created_at DESC
		LIMIT 200`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list quarantine records: %w", err)
	}
	defer rows.Close()

	out := make([]QuarantineRecord, 0)
	for rows.Next() {
		var q QuarantineRecord
		if err := rows.Scan(&q.QuarantineID, &q.TenantID, &q.ConnectionID, &q.SourceType, &q.ReasonCode,
			&q.Description, &q.RawPayloadRef, &q.CorrelationID, &q.Status,
			&q.ReviewedBy, &q.ReviewedAt, &q.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan quarantine record: %w", err)
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// ─── Reconciliation ──────────────────────────────────────────────────────────

type ReconProfile struct {
	ProfileID          string `json:"profile_id"`
	TenantID           string `json:"tenant_id"`
	DomainName         string `json:"domain_name"`
	PartnerName        string `json:"partner_name,omitempty"`
	ReconciliationType string `json:"reconciliation_type"`
	// ToleranceAmount is integer minor units of Currency, read from
	// tolerance_minor_units rather than the superseded NUMERIC column.
	ToleranceAmount int64     `json:"tolerance_minor_units"`
	Currency        string    `json:"currency"`
	IsActive        bool      `json:"is_active"`
	CreatedAt       time.Time `json:"created_at"`
}

func (r *ExtRepository) ListReconciliationProfiles(ctx context.Context, tenantID string) ([]ReconProfile, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT profile_id, tenant_id, domain_name, COALESCE(partner_name, ''), reconciliation_type,
		       COALESCE(tolerance_minor_units, 0), COALESCE(currency, ''), is_active, created_at
		FROM integration.reconciliation_profiles
		WHERE tenant_id = $1::uuid
		ORDER BY domain_name`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list reconciliation profiles: %w", err)
	}
	defer rows.Close()

	out := make([]ReconProfile, 0)
	for rows.Next() {
		var p ReconProfile
		if err := rows.Scan(&p.ProfileID, &p.TenantID, &p.DomainName, &p.PartnerName,
			&p.ReconciliationType, &p.ToleranceAmount, &p.Currency, &p.IsActive, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan reconciliation profile: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type ReconRun struct {
	RunID              string    `json:"run_id"`
	ProfileID          string    `json:"profile_id"`
	TenantID           string    `json:"tenant_id"`
	PeriodStart        time.Time `json:"period_start"`
	PeriodEnd          time.Time `json:"period_end"`
	Status             string    `json:"status"`
	TotalRecords       int64     `json:"total_records"`
	MatchedRecords     int64     `json:"matched_records"`
	DiscrepancyRecords int64     `json:"discrepancy_records"`
	// TotalVariance is integer minor units of Currency, read from
	// total_variance_minor_units. It previously read the NUMERIC total_variance
	// column into this int64, which fails the scan outright for any variance with
	// a fractional part (INT-MON-001).
	TotalVariance int64      `json:"total_variance_minor_units"`
	Currency      string     `json:"currency,omitempty"`
	ErrorMessage  string     `json:"error_message,omitempty"`
	ExecutedAt    *time.Time `json:"executed_at,omitempty"`
	CompletedAt   *time.Time `json:"completed_at,omitempty"`
}

func (r *ExtRepository) ListReconciliationRuns(ctx context.Context, tenantID string) ([]ReconRun, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT run_id, profile_id, tenant_id, period_start, period_end, status,
		       COALESCE(total_records, 0), COALESCE(matched_records, 0),
		       COALESCE(discrepancy_records, 0), COALESCE(total_variance_minor_units, 0),
		       COALESCE(currency, ''), COALESCE(error_message, ''), executed_at, completed_at
		FROM integration.reconciliation_runs
		WHERE tenant_id = $1::uuid
		ORDER BY period_end DESC
		LIMIT 200`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list reconciliation runs: %w", err)
	}
	defer rows.Close()

	out := make([]ReconRun, 0)
	for rows.Next() {
		var run ReconRun
		if err := rows.Scan(&run.RunID, &run.ProfileID, &run.TenantID, &run.PeriodStart, &run.PeriodEnd,
			&run.Status, &run.TotalRecords, &run.MatchedRecords, &run.DiscrepancyRecords,
			&run.TotalVariance, &run.Currency, &run.ErrorMessage, &run.ExecutedAt, &run.CompletedAt); err != nil {
			return nil, fmt.Errorf("scan reconciliation run: %w", err)
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

// ─── INT-EXT-002: telecom, B2B and IDD registries (migration 000011) ─────────

type RoamingBatch struct {
	BatchID                string     `json:"batch_id"`
	TenantID               string     `json:"tenant_id"`
	PartnerName            string     `json:"partner_name"`
	FileType               string     `json:"file_type"`
	FileName               string     `json:"file_name"`
	SequenceNumber         int        `json:"sequence_number"`
	ExpectedRecords        int64      `json:"expected_records"`
	ActualRecords          int64      `json:"actual_records"`
	ControlTotalMinorUnits int64      `json:"control_total_minor_units"`
	CurrencyCode           string     `json:"currency_code,omitempty"`
	State                  string     `json:"state"`
	TimelinessBreach       bool       `json:"timeliness_breach"`
	ReceivedAt             time.Time  `json:"received_at"`
	ProcessedAt            *time.Time `json:"processed_at,omitempty"`
}

func (r *ExtRepository) ListRoamingBatches(ctx context.Context, tenantID string) ([]RoamingBatch, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT batch_id, tenant_id, partner_name, file_type, file_name, sequence_number,
		       expected_records, actual_records, control_total_minor_units,
		       COALESCE(currency_code, ''), state, timeliness_breach, received_at, processed_at
		FROM integration.roaming_batches
		WHERE tenant_id = $1::uuid AND deleted_at IS NULL
		ORDER BY received_at DESC
		LIMIT 200`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list roaming batches: %w", err)
	}
	defer rows.Close()

	out := make([]RoamingBatch, 0)
	for rows.Next() {
		var b RoamingBatch
		if err := rows.Scan(&b.BatchID, &b.TenantID, &b.PartnerName, &b.FileType, &b.FileName,
			&b.SequenceNumber, &b.ExpectedRecords, &b.ActualRecords, &b.ControlTotalMinorUnits,
			&b.CurrencyCode, &b.State, &b.TimelinessBreach, &b.ReceivedAt, &b.ProcessedAt); err != nil {
			return nil, fmt.Errorf("scan roaming batch: %w", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

type ESIMProfile struct {
	ProfileID         string    `json:"profile_id"`
	TenantID          string    `json:"tenant_id"`
	ICCID             string    `json:"iccid"`
	ProfileType       string    `json:"profile_type"`
	RSPSpecVersion    string    `json:"rsp_spec_version"`
	State             string    `json:"state"`
	ActivationCodeRef string    `json:"activation_code_ref,omitempty"`
	MatchingIDRef     string    `json:"matching_id_ref,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
}

func (r *ExtRepository) ListESIMProfiles(ctx context.Context, tenantID string) ([]ESIMProfile, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT profile_id, tenant_id, iccid, profile_type, rsp_spec_version, state,
		       COALESCE(activation_code_ref, ''), COALESCE(matching_id_ref, ''), created_at
		FROM integration.esim_profiles
		WHERE tenant_id = $1::uuid AND deleted_at IS NULL
		ORDER BY created_at DESC
		LIMIT 500`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list esim profiles: %w", err)
	}
	defer rows.Close()

	out := make([]ESIMProfile, 0)
	for rows.Next() {
		var p ESIMProfile
		if err := rows.Scan(&p.ProfileID, &p.TenantID, &p.ICCID, &p.ProfileType, &p.RSPSpecVersion,
			&p.State, &p.ActivationCodeRef, &p.MatchingIDRef, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan esim profile: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type PortabilityRequest struct {
	RequestID         string     `json:"request_id"`
	TenantID          string     `json:"tenant_id"`
	JurisdictionCode  string     `json:"jurisdiction_code"`
	MSISDN            string     `json:"msisdn"`
	DonorOperator     string     `json:"donor_operator"`
	RecipientOperator string     `json:"recipient_operator"`
	Status            string     `json:"status"`
	RejectionReason   string     `json:"rejection_reason,omitempty"`
	RequestedAt       time.Time  `json:"requested_at"`
	CompletedAt       *time.Time `json:"completed_at,omitempty"`
}

func (r *ExtRepository) ListPortabilityRequests(ctx context.Context, tenantID string) ([]PortabilityRequest, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT request_id, tenant_id, jurisdiction_code, msisdn, donor_operator, recipient_operator,
		       status, COALESCE(rejection_reason, ''), requested_at, completed_at
		FROM integration.portability_requests
		WHERE tenant_id = $1::uuid AND deleted_at IS NULL
		ORDER BY requested_at DESC
		LIMIT 200`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list portability requests: %w", err)
	}
	defer rows.Close()

	out := make([]PortabilityRequest, 0)
	for rows.Next() {
		var p PortabilityRequest
		if err := rows.Scan(&p.RequestID, &p.TenantID, &p.JurisdictionCode, &p.MSISDN,
			&p.DonorOperator, &p.RecipientOperator, &p.Status, &p.RejectionReason,
			&p.RequestedAt, &p.CompletedAt); err != nil {
			return nil, fmt.Errorf("scan portability request: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type AS2Exchange struct {
	ExchangeID    string     `json:"exchange_id"`
	TenantID      string     `json:"tenant_id"`
	PartnerID     string     `json:"as2_partner_id"`
	MessageID     string     `json:"message_id"`
	Direction     string     `json:"direction"`
	PayloadRef    string     `json:"payload_ref,omitempty"`
	IsSigned      bool       `json:"is_signed"`
	IsEncrypted   bool       `json:"is_encrypted"`
	IsFinancial   bool       `json:"is_financial"`
	MDNMode       string     `json:"mdn_mode,omitempty"`
	MDNStatus     string     `json:"mdn_status,omitempty"`
	MDNReceivedAt *time.Time `json:"mdn_received_at,omitempty"`
	EvidenceRef   string     `json:"evidence_ref,omitempty"`
	CorrelationID string     `json:"correlation_id,omitempty"`
	SentAt        time.Time  `json:"sent_at"`
}

func (r *ExtRepository) ListAS2Exchanges(ctx context.Context, tenantID string) ([]AS2Exchange, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT exchange_id, tenant_id, as2_partner_id, message_id, direction,
		       COALESCE(payload_ref, ''), is_signed, is_encrypted, is_financial,
		       COALESCE(mdn_mode, ''), COALESCE(mdn_status, ''), mdn_received_at,
		       COALESCE(evidence_ref, ''), COALESCE(correlation_id, ''), sent_at
		FROM integration.as2_exchanges
		WHERE tenant_id = $1::uuid AND deleted_at IS NULL
		ORDER BY sent_at DESC
		LIMIT 200`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list as2 exchanges: %w", err)
	}
	defer rows.Close()

	out := make([]AS2Exchange, 0)
	for rows.Next() {
		var e AS2Exchange
		if err := rows.Scan(&e.ExchangeID, &e.TenantID, &e.PartnerID, &e.MessageID, &e.Direction,
			&e.PayloadRef, &e.IsSigned, &e.IsEncrypted, &e.IsFinancial, &e.MDNMode,
			&e.MDNStatus, &e.MDNReceivedAt, &e.EvidenceRef, &e.CorrelationID, &e.SentAt); err != nil {
			return nil, fmt.Errorf("scan as2 exchange: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

type AS2Certificate struct {
	CertID       string     `json:"cert_id"`
	TenantID     string     `json:"tenant_id"`
	SerialNumber string     `json:"serial_number"`
	Subject      string     `json:"subject"`
	Issuer       string     `json:"issuer"`
	NotBefore    time.Time  `json:"not_before"`
	NotAfter     time.Time  `json:"not_after"`
	AlertDays    int        `json:"alert_days"`
	IsRevoked    bool       `json:"is_revoked"`
	RevokedAt    *time.Time `json:"revoked_at,omitempty"`
}

func (r *ExtRepository) ListAS2Certificates(ctx context.Context, tenantID string) ([]AS2Certificate, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT cert_id, tenant_id, serial_number, subject, issuer, not_before, not_after,
		       alert_days, is_revoked, revoked_at
		FROM integration.as2_certificates
		WHERE tenant_id = $1::uuid AND deleted_at IS NULL
		ORDER BY not_after ASC`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list as2 certificates: %w", err)
	}
	defer rows.Close()

	out := make([]AS2Certificate, 0)
	for rows.Next() {
		var c AS2Certificate
		if err := rows.Scan(&c.CertID, &c.TenantID, &c.SerialNumber, &c.Subject, &c.Issuer,
			&c.NotBefore, &c.NotAfter, &c.AlertDays, &c.IsRevoked, &c.RevokedAt); err != nil {
			return nil, fmt.Errorf("scan as2 certificate: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

type IDD struct {
	IDDID         string     `json:"idd_id"`
	TenantID      string     `json:"tenant_id"`
	ConnectorID   string     `json:"connector_id,omitempty"`
	IDDReference  string     `json:"idd_reference"`
	Title         string     `json:"title"`
	ProviderName  string     `json:"provider_name,omitempty"`
	ConnectorType string     `json:"connector_type,omitempty"`
	IDDVersion    string     `json:"idd_version"`
	StandardRef   string     `json:"standard_ref,omitempty"`
	SchemaVersion string     `json:"schema_version,omitempty"`
	IsCertified   bool       `json:"is_certified"`
	CertifiedAt   *time.Time `json:"certified_at,omitempty"`
	Status        string     `json:"status"`
}

func (r *ExtRepository) ListIDDs(ctx context.Context, tenantID string) ([]IDD, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT idd_id, tenant_id, COALESCE(connector_id::text, ''), idd_reference, title,
		       COALESCE(provider_name, ''), COALESCE(connector_type, ''), idd_version,
		       COALESCE(standard_ref, ''), COALESCE(schema_version, ''),
		       is_certified, certified_at, status
		FROM integration.idds
		WHERE tenant_id = $1::uuid AND deleted_at IS NULL
		ORDER BY idd_reference, idd_version DESC`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list idds: %w", err)
	}
	defer rows.Close()

	out := make([]IDD, 0)
	for rows.Next() {
		var d IDD
		if err := rows.Scan(&d.IDDID, &d.TenantID, &d.ConnectorID, &d.IDDReference, &d.Title,
			&d.ProviderName, &d.ConnectorType, &d.IDDVersion, &d.StandardRef,
			&d.SchemaVersion, &d.IsCertified, &d.CertifiedAt, &d.Status); err != nil {
			return nil, fmt.Errorf("scan idd: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

type GatewaySession struct {
	SessionID     string     `json:"session_id"`
	GatewayID     string     `json:"gateway_id"`
	TenantID      string     `json:"tenant_id"`
	ProviderName  string     `json:"provider_name,omitempty"`
	SystemID      string     `json:"system_id,omitempty"`
	BindState     string     `json:"bind_state"`
	ThroughputTPS int        `json:"throughput_tps"`
	WindowSize    int        `json:"window_size"`
	IsRedundant   bool       `json:"is_redundant"`
	ConnectedAt   *time.Time `json:"connected_at,omitempty"`
}

// GetGatewaySession returns the most recent session for a gateway, or nil when
// the gateway has never bound. Nil is a real answer: a gateway that has never
// connected is not the same as one that is connected, and returning a synthetic
// BOUND state is how a dead SMPP link reads as healthy.
func (r *ExtRepository) GetGatewaySession(ctx context.Context, tenantID, gatewayID string) (*GatewaySession, error) {
	var s GatewaySession
	err := r.pool.QueryRow(ctx, `
		SELECT session_id, gateway_id, tenant_id, COALESCE(provider_name, ''),
		       COALESCE(system_id, ''), bind_state, throughput_tps, window_size,
		       is_redundant, connected_at
		FROM integration.telecom_gateway_sessions
		WHERE tenant_id = $1::uuid AND gateway_id = $2::uuid AND deleted_at IS NULL
		ORDER BY connected_at DESC NULLS LAST
		LIMIT 1`, tenantID, gatewayID).
		Scan(&s.SessionID, &s.GatewayID, &s.TenantID, &s.ProviderName, &s.SystemID,
			&s.BindState, &s.ThroughputTPS, &s.WindowSize, &s.IsRedundant, &s.ConnectedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get gateway session: %w", err)
	}
	return &s, nil
}

// ─── Writes ──────────────────────────────────────────────────────────────────

// ErrConnectorNotFound means no connector with that id belongs to the tenant.
var ErrConnectorNotFound = errors.New("connector not found for tenant")

// CreateConnection inserts a connection and returns its id and stored status.
//
// The connector is read in the same statement, so a tenant can only attach a
// connection to its own connector (the foreign key alone would accept any
// tenant's). An empty status or region takes the table default.
func (r *ExtRepository) CreateConnection(ctx context.Context, tenantID string, c Connection) (id, status string, err error) {
	err = r.pool.QueryRow(ctx, `
		INSERT INTO integration.integration_connections
			(tenant_id, connector_id, connection_name, environment, connection_mode,
			 status, endpoint_url, region)
		SELECT k.tenant_id, k.connector_id, $3::text, $4::text, $5::text,
		       COALESCE(NULLIF($6::text, ''), 'ACTIVE'), NULLIF($7::text, ''),
		       COALESCE(NULLIF($8::text, ''), 'us-east-1')
		  FROM integration.connectors k
		 WHERE k.tenant_id = $1::uuid AND k.connector_id = $2::uuid
		RETURNING connection_id::text, status`,
		tenantID, c.ConnectorID, c.ConnectionName, c.Environment, c.ConnectionMode,
		c.Status, c.EndpointURL, c.Region).Scan(&id, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", ErrConnectorNotFound
	}
	if err != nil {
		return "", "", fmt.Errorf("create connection: %w", err)
	}
	return id, status, nil
}

// ErrConnectionNotFound means no connection with that id belongs to the tenant.
var ErrConnectionNotFound = errors.New("connection not found for tenant")

// NewMTLSProfile is what registering an mTLS profile needs (migration 000010).
// Empty RiskTier and TLSMinVersion take the table defaults (HIGH, TLS1.3).
type NewMTLSProfile struct {
	ConnectionID        string
	RiskTier            string
	ClientCertVaultPath string
	CABundleVaultPath   string
	ServerNameIndicator string
	TLSMinVersion       string
}

// CreateMTLSProfile registers a profile against one of the tenant's
// connections and returns its id. The connection is read in the same
// statement, so a profile can never be attached to another tenant's
// connection; ErrConnectionNotFound when it is not the tenant's.
func (r *ExtRepository) CreateMTLSProfile(ctx context.Context, tenantID string, p NewMTLSProfile) (string, error) {
	var id string
	err := r.pool.QueryRow(ctx, `
		INSERT INTO integration.mtls_profiles
		       (connection_id, tenant_id, risk_tier, client_cert_vault_path, ca_bundle_vault_path,
		        server_name_indicator, tls_min_version, status)
		SELECT c.connection_id, c.tenant_id, COALESCE(NULLIF($3::text, ''), 'HIGH'), $4::text, $5::text,
		       NULLIF($6::text, ''), COALESCE(NULLIF($7::text, ''), 'TLS1.3'), 'ACTIVE'
		  FROM integration.integration_connections c
		 WHERE c.tenant_id = $1::uuid AND c.connection_id = $2::uuid
		RETURNING mtls_profile_id::text`,
		tenantID, p.ConnectionID, p.RiskTier, p.ClientCertVaultPath, p.CABundleVaultPath,
		p.ServerNameIndicator, p.TLSMinVersion).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrConnectionNotFound
	}
	if err != nil {
		return "", fmt.Errorf("create mtls profile: %w", err)
	}
	return id, nil
}
