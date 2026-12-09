package http

import (
	"strings"
	"testing"
)

func TestMTLSProfileRequestValidation(t *testing.T) {
	good := mtlsProfileRequest{
		ConnectionID:        "8f14e45f-ceea-467a-9575-3b8f1a7c2d10",
		ClientCertVaultPath: "secret/mtls/partner/client",
		CABundleVaultPath:   "secret/mtls/partner/ca",
	}
	if p := good.validate(); p != "" {
		t.Fatalf("valid request refused: %s", p)
	}

	cases := map[string]func(*mtlsProfileRequest){
		"connection_id":                      func(q *mtlsProfileRequest) { q.ConnectionID = "not-a-uuid" },
		"client_cert_vault_path is required": func(q *mtlsProfileRequest) { q.ClientCertVaultPath = " " },
		"ca_bundle_vault_path is required":   func(q *mtlsProfileRequest) { q.CABundleVaultPath = "" },
		// Pasted key material must never be stored as a "path".
		"not certificate or key content": func(q *mtlsProfileRequest) {
			q.ClientCertVaultPath = "-----BEGIN PRIVATE KEY-----"
		},
		"at most 500": func(q *mtlsProfileRequest) { q.CABundleVaultPath = strings.Repeat("a", 501) },
		"risk_tier":   func(q *mtlsProfileRequest) { q.RiskTier = "CRITICAL" },
		// TLS 1.0/1.1 are prohibited (BCP 195); the table only allows 1.2/1.3.
		"tls_min_version": func(q *mtlsProfileRequest) { q.TLSMinVersion = "TLS1.1" },
	}
	for want, mutate := range cases {
		q := good
		mutate(&q)
		if p := q.validate(); !strings.Contains(p, want) {
			t.Errorf("%s: validate() = %q", want, p)
		}
	}
}
