// Package configguard provides shared, fail-fast validation for service
// configuration that must hold before a service accepts traffic (CLAUDE.md
// Section 15 — Security Baseline). Centralising these checks keeps every
// service's boot-time guarantees identical instead of drifting per service.
package configguard

import (
	"fmt"
	"strings"
)

// ValidateDSN enforces the database-connection security baseline:
//   - the DSN must be non-empty (no silent fallback to a localhost default), and
//   - it must not disable TLS (sslmode=disable) outside an explicitly allowed
//     local-dev context.
//
// allowInsecure should be wired to a dev-only env flag (e.g. ALLOW_INSECURE_DB),
// so production boots fail closed while local development can still opt in.
func ValidateDSN(dsn string, allowInsecure bool) error {
	if strings.TrimSpace(dsn) == "" {
		return fmt.Errorf("POSTGRES_DSN is required (no insecure default; set a DSN with sslmode=require or verify-full)")
	}
	if !allowInsecure && strings.Contains(dsn, "sslmode=disable") {
		return fmt.Errorf("POSTGRES_DSN uses sslmode=disable (plaintext); set sslmode=require/verify-full, or ALLOW_INSECURE_DB=true for local dev only")
	}
	return nil
}
