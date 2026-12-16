package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/integration-ecosystem/internal/domain/connector"
)

type connectorRepository struct {
	pool *pgxpool.Pool
}

func NewConnectorRepository(pool *pgxpool.Pool) connector.ConnectorRepository {
	return &connectorRepository{pool: pool}
}

func (r *connectorRepository) Create(ctx context.Context, c *connector.Connector) error {
	db := GetQueryer(ctx, r.pool)

	var retryJSON []byte
	var err error
	if c.RetryPolicy != nil {
		retryJSON, err = json.Marshal(c.RetryPolicy)
		if err != nil {
			return err
		}
	}

	_, err = db.Exec(ctx, `
		INSERT INTO integration.connectors (
			connector_id, tenant_id, brand_id, data_residency_region,
			connector_name, connector_type, provider_name, status,
			base_url, api_version, auth_type, vault_credential_path,
			sandbox_vault_path, rate_limit_per_minute, timeout_ms, retry_policy,
			health_check_url, webhook_secret_vault_path,
			contract_version, evidence_id, correlation_id,
			created_at, updated_at, version,
			tenancy_mode, contracting_entity, credential_scope,
			funds_flow_mode, merchant_or_payee_role, regulated_role,
			data_processing_role, revenue_presentation, arrangement_version,
			uat_mode
		) VALUES (
			$1::uuid, $2::uuid, $3::uuid, $4,
			$5, $6, $7, $8,
			NULLIF($9,''), NULLIF($10,''), $11, $12,
			NULLIF($13,''), NULLIF($14,0), $15, $16::jsonb,
			NULLIF($17,''), NULLIF($18,''),
			NULLIF($19,''), NULLIF($20,''), NULLIF($21,''),
			$22, $23, $24,
			NULLIF($25,''), NULLIF($26,''), NULLIF($27,''),
			NULLIF($28,''), NULLIF($29,''), NULLIF($30,''),
			NULLIF($31,''), NULLIF($32,''), NULLIF($33,''),
			COALESCE(NULLIF($34,''), 'PROVIDER_SANDBOX')
		)`,
		c.ConnectorID, c.TenantID, c.BrandID, c.DataResidencyRegion,
		c.ConnectorName, c.ConnectorType, c.ProviderName, c.Status,
		c.BaseURL, c.APIVersion, c.AuthType, c.VaultCredentialPath,
		c.SandboxVaultPath, c.RateLimitPerMinute, c.TimeoutMs, retryJSON,
		c.HealthCheckURL, c.WebhookSecretVaultPath,
		c.ContractVersion, c.EvidenceID, c.CorrelationID,
		c.CreatedAt, c.UpdatedAt, c.Version,
		c.TenancyMode, c.ContractingEntity, c.CredentialScope,
		c.FundsFlowMode, c.MerchantOrPayeeRole, c.RegulatedRole,
		c.DataProcessingRole, c.RevenuePresentation, c.ArrangementVersion,
		c.UATMode,
	)
	return err
}

func (r *connectorRepository) GetByID(ctx context.Context, id string) (*connector.Connector, error) {
	db := GetQueryer(ctx, r.pool)

	row := db.QueryRow(ctx, `
		SELECT
			connector_id, tenant_id, brand_id, data_residency_region,
			connector_name, connector_type, provider_name, status,
			COALESCE(base_url,''), COALESCE(api_version,''), auth_type, vault_credential_path,
			COALESCE(sandbox_vault_path,''), COALESCE(rate_limit_per_minute,0), timeout_ms,
			retry_policy,
			COALESCE(health_check_url,''), COALESCE(webhook_secret_vault_path,''),
			COALESCE(contract_version,''), COALESCE(evidence_id,''), COALESCE(correlation_id,''),
			created_at, updated_at, version,
			COALESCE(tenancy_mode,''), COALESCE(contracting_entity,''), COALESCE(credential_scope,''),
			COALESCE(funds_flow_mode,''), COALESCE(merchant_or_payee_role,''),
			COALESCE(regulated_role,''), COALESCE(data_processing_role,''),
			COALESCE(revenue_presentation,''), COALESCE(arrangement_version,''),
			certified_at, COALESCE(certified_by,''), COALESCE(scope_type,'TENANT'), uat_mode,
			COALESCE(suspended_from,'')
		FROM integration.connectors
		WHERE connector_id = $1::uuid AND tenant_id = $2::uuid
	`, id, GetTenantID(ctx))

	return scanConnector(row)
}

func (r *connectorRepository) ListByTenant(ctx context.Context, tenantID, connType, status string) ([]connector.Connector, error) {
	// Defence-in-depth: an empty tenantID would cause ''::uuid to fail in
	// PostgreSQL with "invalid input syntax for type uuid", which propagates as
	// an unhandled DB error → 500. The handler already guards this with
	// isValidUUID, but this layer protects every caller of the repo directly
	// (e.g. tests, background jobs) as well.
	if tenantID == "" {
		return nil, nil
	}

	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT
			connector_id, tenant_id, brand_id, data_residency_region,
			connector_name, connector_type, provider_name, status,
			COALESCE(base_url,''), COALESCE(api_version,''), auth_type, vault_credential_path,
			COALESCE(sandbox_vault_path,''), COALESCE(rate_limit_per_minute,0), timeout_ms,
			retry_policy,
			COALESCE(health_check_url,''), COALESCE(webhook_secret_vault_path,''),
			COALESCE(contract_version,''), COALESCE(evidence_id,''), COALESCE(correlation_id,''),
			created_at, updated_at, version,
			COALESCE(tenancy_mode,''), COALESCE(contracting_entity,''), COALESCE(credential_scope,''),
			COALESCE(funds_flow_mode,''), COALESCE(merchant_or_payee_role,''),
			COALESCE(regulated_role,''), COALESCE(data_processing_role,''),
			COALESCE(revenue_presentation,''), COALESCE(arrangement_version,''),
			certified_at, COALESCE(certified_by,''), COALESCE(scope_type,'TENANT'), uat_mode,
			COALESCE(suspended_from,'')
		FROM integration.connectors
		WHERE tenant_id = NULLIF($1,'')::uuid
	`
	args := []any{tenantID}
	argIdx := 2

	if connType != "" {
		query += " AND connector_type = $" + itoa(argIdx)
		args = append(args, connType)
		argIdx++
	}
	if status != "" {
		query += " AND status = $" + itoa(argIdx)
		args = append(args, status)
	}
	query += " ORDER BY created_at DESC"

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []connector.Connector
	for rows.Next() {
		c, err := scanConnector(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, *c)
	}
	return result, rows.Err()
}

func (r *connectorRepository) Update(ctx context.Context, c *connector.Connector) error {
	db := GetQueryer(ctx, r.pool)

	var retryJSON []byte
	var err error
	if c.RetryPolicy != nil {
		retryJSON, err = json.Marshal(c.RetryPolicy)
		if err != nil {
			return err
		}
	}

	tag, err := db.Exec(ctx, `
		UPDATE integration.connectors SET
			connector_name          = $1,
			status                  = $2,
			base_url                = NULLIF($3,''),
			api_version             = NULLIF($4,''),
			rate_limit_per_minute   = NULLIF($5,0),
			timeout_ms              = $6,
			retry_policy            = $7::jsonb,
			health_check_url        = NULLIF($8,''),
			contract_version        = NULLIF($9,''),
			updated_at              = $10,
			-- Credential submission repoints these once the secret is stored, so
			-- the invocation layer resolves from where it actually landed.
			vault_credential_path   = $23,
			sandbox_vault_path      = NULLIF($24,''),
			tenancy_mode            = NULLIF($14,''),
			contracting_entity      = NULLIF($15,''),
			credential_scope        = NULLIF($16,''),
			funds_flow_mode         = NULLIF($17,''),
			merchant_or_payee_role  = NULLIF($18,''),
			regulated_role          = NULLIF($19,''),
			data_processing_role    = NULLIF($20,''),
			revenue_presentation    = NULLIF($21,''),
			arrangement_version     = NULLIF($22,''),
			-- INT-LCM-004: certification evidence is written by the same update as
			-- the state change, so a CERTIFIED row can never lack the record of
			-- who certified it. COALESCE keeps it once set — certification is not
			-- re-stamped by an unrelated update.
			certified_at            = COALESCE(certified_at, $25),
			certified_by            = COALESCE(certified_by, NULLIF($26,'')),
			scope_type              = COALESCE(NULLIF($27,''), scope_type),
			uat_mode                = COALESCE(NULLIF($28,''), uat_mode),
			suspended_from          = NULLIF($29,''),
			version                 = version + 1
		WHERE connector_id = $11::uuid AND tenant_id = $12::uuid AND version = $13
	`,
		c.ConnectorName, c.Status,
		c.BaseURL, c.APIVersion,
		c.RateLimitPerMinute, c.TimeoutMs, retryJSON,
		c.HealthCheckURL, c.ContractVersion,
		time.Now().UTC(),
		c.ConnectorID, c.TenantID, c.Version,
		c.TenancyMode, c.ContractingEntity, c.CredentialScope,
		c.FundsFlowMode, c.MerchantOrPayeeRole, c.RegulatedRole,
		c.DataProcessingRole, c.RevenuePresentation, c.ArrangementVersion,
		c.VaultCredentialPath, c.SandboxVaultPath,
		c.CertifiedAt, c.CertifiedBy, c.ScopeType, c.UATMode,
		c.SuspendedFrom,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("connector update failed: record not found or version conflict")
	}
	c.Version++
	return nil
}

// scanConnector works for both pgx.Row and pgx.Rows via the common Scan interface.
type scanner interface {
	Scan(dest ...any) error
}

func scanConnector(s scanner) (*connector.Connector, error) {
	c := &connector.Connector{}
	var retryJSON []byte
	err := s.Scan(
		&c.ConnectorID, &c.TenantID, &c.BrandID, &c.DataResidencyRegion,
		&c.ConnectorName, &c.ConnectorType, &c.ProviderName, &c.Status,
		&c.BaseURL, &c.APIVersion, &c.AuthType, &c.VaultCredentialPath,
		&c.SandboxVaultPath, &c.RateLimitPerMinute, &c.TimeoutMs,
		&retryJSON,
		&c.HealthCheckURL, &c.WebhookSecretVaultPath,
		&c.ContractVersion, &c.EvidenceID, &c.CorrelationID,
		&c.CreatedAt, &c.UpdatedAt, &c.Version,
		&c.TenancyMode, &c.ContractingEntity, &c.CredentialScope,
		&c.FundsFlowMode, &c.MerchantOrPayeeRole, &c.RegulatedRole,
		&c.DataProcessingRole, &c.RevenuePresentation, &c.ArrangementVersion,
		&c.CertifiedAt, &c.CertifiedBy, &c.ScopeType, &c.UATMode,
		&c.SuspendedFrom,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(retryJSON) > 0 {
		var rp connector.RetryPolicy
		if err := json.Unmarshal(retryJSON, &rp); err == nil {
			c.RetryPolicy = &rp
		}
	}
	return c, nil
}

func itoa(i int) string {
	const digits = "0123456789"
	if i < 10 {
		return string(digits[i])
	}
	return fmt.Sprintf("%d", i)
}
