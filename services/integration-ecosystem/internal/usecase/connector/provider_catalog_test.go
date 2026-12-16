package connector

import (
	"context"
	"errors"
	"testing"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/providercatalog"
)

type capturingRepo struct {
	isoConnectorRepo
	created *connector.Connector
}

func (r *capturingRepo) Create(_ context.Context, c *connector.Connector) error {
	cp := *c
	r.created = &cp
	return nil
}

func registerReq(provider string) RegisterConnectorRequest {
	return RegisterConnectorRequest{
		ConnectorID: "c3c3c3c3-0000-4000-8000-00000000000c", TenantID: isoTenantA, BrandID: isoTenantA,
		DataResidencyRegion: "UK", ConnectorName: "Transatel Zoiko Mobile UK", ProviderName: provider,
		VaultCredentialPath: "secret/data/tenants/x/connectors/y",
	}
}

// A connector for a listed provider gets the catalogue's settings for what it
// leaves out (#172).
func TestRegisterFillsSettingsFromTheProviderCatalog(t *testing.T) {
	repo := &capturingRepo{isoConnectorRepo: isoConnectorRepo{rows: map[string]connector.Connector{}}}
	uc := NewConnectorUsecase(repo, &isoOutbox{}, isoTx{})
	if err := uc.RegisterConnector(isoCtx(isoTenantA), registerReq("Transatel")); err != nil {
		t.Fatal(err)
	}
	c := repo.created
	if c == nil || c.BaseURL != "https://api.transatel.com" || c.AuthType != "OAUTH2_CLIENT_CREDENTIALS" ||
		c.ConnectorType != "MVNE_PLATFORM" || c.UATMode != "PRODUCTION_TEST_SUBSCRIBERS" || c.TimeoutMs != 30000 {
		t.Fatalf("created %+v", c)
	}
}

func TestRegisterRefusesAContradictingAuthType(t *testing.T) {
	repo := &capturingRepo{isoConnectorRepo: isoConnectorRepo{rows: map[string]connector.Connector{}}}
	uc := NewConnectorUsecase(repo, &isoOutbox{}, isoTx{})
	req := registerReq("transatel")
	req.AuthType = "API_KEY"
	if err := uc.RegisterConnector(isoCtx(isoTenantA), req); !errors.Is(err, providercatalog.ErrSettingsMismatch) || repo.created != nil {
		t.Fatalf("got %v, created %v", err, repo.created != nil)
	}
}
