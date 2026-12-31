package main

import (
	"context"
	"os"
	"time"

	"zoikonex/order-management-provisioning/internal/config"
	httpDelivery "zoikonex/order-management-provisioning/internal/delivery/http"
	"zoikonex/order-management-provisioning/internal/preflight"
)

// preflightTimeout bounds one whole preflight run.
const preflightTimeout = 3 * time.Minute

// runPreflight is `server preflight` (issue #230 deployment gate). It reads the
// same environment the server does, never opens the ordering database, and
// returns the process exit code: 0 only when every check passed.
func runPreflight() int {
	cfg := config.Load()
	ctx, cancel := context.WithTimeout(context.Background(), preflightTimeout)
	defer cancel()
	report := preflight.Run(ctx, preflight.Config{
		TokenURL:           cfg.IdentityTokenURL,
		IntegrationURL:     cfg.IntegrationEcosystemURL,
		CatalogueURL:       cfg.CatalogueURL,
		ProviderCredsFile:  cfg.ProviderCredentialsFile,
		CatalogueCredsFile: cfg.CatalogueCredentialsFile,
		JWKSURL:            cfg.IdentityJWKSURL,
		ExpectedIssuer:     os.Getenv("JWT_EXPECTED_ISSUER"),
		ExpectedAudience:   os.Getenv("JWT_EXPECTED_AUDIENCE"),
		ExcludedBrands:     os.Getenv("ORDERING_PREFLIGHT_EXCLUDED_BRANDS"),
		NewVerifier:        newJWKSVerifier,
	})
	report.Write(os.Stdout)
	if report.Failed() {
		return 1
	}
	return 0
}

// jwksVerifier adapts the service's own JWKS verifier. The preflight only
// builds it after IDENTITY_JWKS_URL is confirmed set, so the development
// fallback (a self-generated key) is never used.
type jwksVerifier struct{ v *httpDelivery.JWTVerifier }

func newJWKSVerifier(jwksURL string) (preflight.Verifier, error) {
	v, err := httpDelivery.NewJWTVerifier(jwksURL)
	if err != nil {
		return nil, err
	}
	return jwksVerifier{v: v}, nil
}

func (j jwksVerifier) Verify(token string) (*preflight.Claims, error) {
	c, err := j.v.VerifyToken(token)
	if err != nil {
		return nil, err
	}
	return &preflight.Claims{
		Iss: c.Iss, Aud: c.Aud, TenantID: c.TenantID, BrandID: c.BrandID,
		IdentityType: c.IdentityType, Roles: c.Roles,
	}, nil
}
