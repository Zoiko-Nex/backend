package nexus

import (
	"context"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	domonb "zoikonex/integration-ecosystem/internal/domain/onboarding"
)

// GatewayTokens lets the outbound gateway use TokenProvider for
// JWT_PASSWORD_GRANT connectors.
//
// The gateway resolves the connector's production credential path
// (connectors.vault_credential_path), so tokens are requested for the production
// environment. MVNOC provides no separate UAT environment (2026-10-21): UAT runs
// against production with designated test SIMs.
type GatewayTokens struct {
	Provider *TokenProvider
}

// Token returns a cached or freshly issued bearer token for the connector.
func (g GatewayTokens) Token(ctx context.Context, conn *connector.Connector, vaultPath string) (string, error) {
	return g.Provider.Token(ctx, TokenRequest{
		TenantID:    conn.TenantID,
		ConnectorID: conn.ConnectorID,
		Environment: domonb.EnvProduction,
		VaultPath:   vaultPath,
	})
}

// Invalidate drops the connector's cached token if it is the one the provider
// refused.
func (g GatewayTokens) Invalidate(conn *connector.Connector, rejected string) {
	g.Provider.Invalidate(conn.TenantID, conn.ConnectorID, domonb.EnvProduction, rejected)
}
