package config

import "testing"

func TestValidateRefusesStaleSimulatedGatewayFlagInProduction(t *testing.T) {
	base := Config{PostgresDSN: "postgres://x", SimulatedGatewayRequested: true, EvidenceLedgerGRPCAddr: "evidence-ledger:50056"}
	for env, wantErr := range map[string]bool{
		"production": true, "PROD": true, " Production ": true,
		"": false, "dev": false, "qa": false, "staging": false,
	} {
		t.Setenv("APP_ENV", env)
		if err := base.Validate(); (err != nil) != wantErr {
			t.Errorf("APP_ENV=%q: err=%v, want error=%v", env, err, wantErr)
		}
	}
	t.Setenv("APP_ENV", "production")
	if err := (Config{PostgresDSN: "postgres://x", EvidenceLedgerGRPCAddr: "evidence-ledger:50056"}).Validate(); err != nil {
		t.Errorf("production without the simulated gateway should validate: %v", err)
	}
}

// Production must name the evidence ledger; elsewhere it may be left unset.
func TestValidateRequiresEvidenceLedgerInProduction(t *testing.T) {
	cfg := Config{PostgresDSN: "postgres://x"}
	t.Setenv("APP_ENV", "production")
	if err := cfg.Validate(); err == nil {
		t.Error("production without EVIDENCE_LEDGER_GRPC_ADDR must be refused")
	}
	t.Setenv("APP_ENV", "dev")
	if err := cfg.Validate(); err != nil {
		t.Errorf("dev without the address should validate: %v", err)
	}
}
