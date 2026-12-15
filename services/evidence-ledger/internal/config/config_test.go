package config

import "testing"

// In production the signer must use a persistent key; outside production the
// ephemeral dev/CI key is still allowed.
func TestValidateRequiresPersistentSigningKeyInProduction(t *testing.T) {
	const dsn = "postgres://u:p@db:5432/evidence?sslmode=require"
	ephemeral := Config{PostgresDSN: dsn, EvidenceAllowEphemeralKey: true}
	noKey := Config{PostgresDSN: dsn}
	withKey := Config{PostgresDSN: dsn, EvidenceSigningKeyPath: "/run/secrets/evidence_signing_key"}

	for _, tc := range []struct {
		env     string
		cfg     Config
		wantErr bool
	}{
		{"production", ephemeral, true},
		{" PROD ", ephemeral, true},
		{"production", noKey, true},
		{"production", withKey, false},
		{"", ephemeral, false},
		{"dev", noKey, false},
		{"qa", ephemeral, false},
	} {
		t.Setenv("APP_ENV", tc.env)
		t.Setenv("ALLOW_INSECURE_DB", "")
		if err := tc.cfg.Validate(); (err != nil) != tc.wantErr {
			t.Errorf("APP_ENV=%q cfg=%+v: err=%v, want error=%v", tc.env, tc.cfg, err, tc.wantErr)
		}
	}
}
