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
	ConnectionID   string     `json:"connection_id"`
	TenantID       string     `json:"tenant_id"`
	ConnectorID    string     `json:"connector_id"`
	ConnectionName string     `json:"connection_name"`
	Environment    string     `json:"environment"`
	ConnectionMode string     `json:"connection_mode"`
	Status         string     `json:"status"`
	EndpointURL    string     `json:"endpoint_url"`
	Region         string     `json:"region"`
	DisabledReason string     `json:"disabled_reason,omitempty"`
	DisabledAt     *time.Time `json:"disabled_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

func (r *ExtRepository) ListConnections(ctx context.Context, tenantID string) ([]Connection, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT connection_id, tenant_id, connector_id, connection_name, environment,
		       connection_mode, status, COALESCE(endpoint_url, ''), COALESCE(region, ''),
		       COALESCE(disabled_reason, ''), disabled_at, created_at
		FROM integration.integration_connections
		WHERE tenant_id = $1::uuid AND deleted_at IS NULL
		ORDER BY created_at DESC`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list connections: %w", err)
	}
	defer rows.Close()

	out := make([]Connection, 0)
	for rows.Next() {
		var c Connection
		if err := rows.Scan(&c.ConnectionID, &c.TenantID, &c.ConnectorID, &c.ConnectionName,
			&c.Environment, &c.ConnectionMode, &c.Status, &c.EndpointURL, &c.Region,
			&c.DisabledReason, &c.DisabledAt, &c.CreatedAt); err != nil {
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
func (r *ExtRepository) KillSwitchConnection(ctx context.Context, tenantID, connectionID, reason string) (bool, error) {
	tag, err := r.pool.Exec(ctx, `
		UPDATE integration.integration_connections
		SET status = 'DISABLED', disabled_reason = $3, disabled_at = NOW(), updated_at = NOW()
		WHERE tenant_id = $1::uuid AND connection_id = $2::uuid AND deleted_at IS NULL`,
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

type AS2Partner struct {
	PartnerID   string    `json:"as2_partner_id"`
	TenantID    string    `json:"tenant_id"`
	PartnerName string    `json:"partner_name"`
	AS2ID       string    `json:"as2_id"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
}

func (r *ExtRepository) ListAS2Partners(ctx context.Context, tenantID string) ([]AS2Partner, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT as2_partner_id, tenant_id, partner_name, COALESCE(as2_id, ''), status, created_at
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
		if err := rows.Scan(&p.PartnerID, &p.TenantID, &p.PartnerName, &p.AS2ID,
			&p.Status, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan as2 partner: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type MTLSProfile struct {
	ProfileID   string    `json:"mtls_profile_id"`
	TenantID    string    `json:"tenant_id"`
	ProfileName string    `json:"profile_name"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
}

func (r *ExtRepository) ListMTLSProfiles(ctx context.Context, tenantID string) ([]MTLSProfile, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT mtls_profile_id, tenant_id, profile_name, status, created_at
		FROM integration.mtls_profiles
		WHERE tenant_id = $1::uuid
		ORDER BY profile_name`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list mtls profiles: %w", err)
	}
	defer rows.Close()

	out := make([]MTLSProfile, 0)
	for rows.Next() {
		var p MTLSProfile
		if err := rows.Scan(&p.ProfileID, &p.TenantID, &p.ProfileName, &p.Status, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan mtls profile: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ─── Health snapshots ────────────────────────────────────────────────────────

type HealthSnapshot struct {
	SnapshotID   string    `json:"snapshot_id"`
	ConnectionID string    `json:"connection_id"`
	TenantID     string    `json:"tenant_id"`
	HealthState  string    `json:"health_state"`
	CapturedAt   time.Time `json:"captured_at"`
}

// GetConnectionHealth returns the most recent snapshot, or nil when the
// connection has never been probed. Nil is a real answer here — "we have never
// checked" is different from "it is healthy", and conflating them is how a dead
// integration reads as green.
func (r *ExtRepository) GetConnectionHealth(ctx context.Context, tenantID, connectionID string) (*HealthSnapshot, error) {
	var h HealthSnapshot
	err := r.pool.QueryRow(ctx, `
		SELECT snapshot_id, connection_id, tenant_id, health_state, captured_at
		FROM integration.integration_health_snapshots
		WHERE tenant_id = $1::uuid AND connection_id = $2::uuid
		ORDER BY captured_at DESC
		LIMIT 1`, tenantID, connectionID).
		Scan(&h.SnapshotID, &h.ConnectionID, &h.TenantID, &h.HealthState, &h.CapturedAt)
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
	ProfileID          string    `json:"profile_id"`
	TenantID           string    `json:"tenant_id"`
	DomainName         string    `json:"domain_name"`
	PartnerName        string    `json:"partner_name,omitempty"`
	ReconciliationType string    `json:"reconciliation_type"`
	ToleranceAmount    int64     `json:"tolerance_amount"`
	Currency           string    `json:"currency"`
	IsActive           bool      `json:"is_active"`
	CreatedAt          time.Time `json:"created_at"`
}

func (r *ExtRepository) ListReconciliationProfiles(ctx context.Context, tenantID string) ([]ReconProfile, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT profile_id, tenant_id, domain_name, COALESCE(partner_name, ''), reconciliation_type,
		       COALESCE(tolerance_amount, 0), COALESCE(currency, ''), is_active, created_at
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
	RunID              string     `json:"run_id"`
	ProfileID          string     `json:"profile_id"`
	TenantID           string     `json:"tenant_id"`
	PeriodStart        time.Time  `json:"period_start"`
	PeriodEnd          time.Time  `json:"period_end"`
	Status             string     `json:"status"`
	TotalRecords       int64      `json:"total_records"`
	MatchedRecords     int64      `json:"matched_records"`
	DiscrepancyRecords int64      `json:"discrepancy_records"`
	TotalVariance      int64      `json:"total_variance"`
	Currency           string     `json:"currency,omitempty"`
	ExecutedAt         *time.Time `json:"executed_at,omitempty"`
	CompletedAt        *time.Time `json:"completed_at,omitempty"`
}

func (r *ExtRepository) ListReconciliationRuns(ctx context.Context, tenantID string) ([]ReconRun, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT run_id, profile_id, tenant_id, period_start, period_end, status,
		       COALESCE(total_records, 0), COALESCE(matched_records, 0),
		       COALESCE(discrepancy_records, 0), COALESCE(total_variance, 0),
		       COALESCE(currency, ''), executed_at, completed_at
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
			&run.TotalVariance, &run.Currency, &run.ExecutedAt, &run.CompletedAt); err != nil {
			return nil, fmt.Errorf("scan reconciliation run: %w", err)
		}
		out = append(out, run)
	}
	return out, rows.Err()
}
