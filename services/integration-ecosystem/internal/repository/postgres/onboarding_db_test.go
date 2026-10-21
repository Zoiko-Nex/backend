package postgres

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"zoikonex/integration-ecosystem/internal/domain/onboarding"
)

// Every credential transition goes through MarkStatus: rotation when a new
// credential is submitted for the same environment, revocation, and the
// compromise path. Found end to end: the second submission for an environment
// failed with SQLSTATE 42P08 because one parameter was used both as the status
// column value and in a text comparison.
func TestCredentialStatusTransitions(t *testing.T) {
	pool := testPool(t)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	connector := createTestConnector(t, pool, tenant)
	repo := NewCredentialRepository(pool)

	create := func() string {
		now := time.Now().UTC()
		c := &onboarding.Credential{
			CredentialID: uuid.NewString(), ConnectorID: connector, TenantID: tenant, DataResidencyRegion: "us",
			Environment: onboarding.EnvProduction, CredentialType: "JWT_PASSWORD_GRANT", VaultPath: "zoikonex/test",
			Fingerprint: "fp", Status: onboarding.CredActive, SubmittedBy: "maker", CreatedAt: now, UpdatedAt: now, Version: 1,
		}
		if err := repo.Create(ctx, c); err != nil {
			t.Fatal(err)
		}
		return c.CredentialID
	}

	for _, tc := range []struct {
		status, actor, note string
		revokedBy           string
	}{
		{onboarding.CredRotated, "maker", "", ""},
		{onboarding.CredRevoked, "checker", "contract ended", "checker"},
		{onboarding.CredCompromised, "security", "shared over chat", "security"},
	} {
		id := create()
		if err := repo.MarkStatus(ctx, id, tc.status, tc.actor, tc.note); err != nil {
			t.Fatalf("%s: %v", tc.status, err)
		}
		got, err := repo.GetByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != tc.status || got.RevokedBy != tc.revokedBy {
			t.Errorf("%s: status %s, revoked_by %q", tc.status, got.Status, got.RevokedBy)
		}
		if (tc.status == onboarding.CredRotated) != (got.RotatedAt != nil) {
			t.Errorf("%s: rotated_at %v", tc.status, got.RotatedAt)
		}
		if (tc.status == onboarding.CredCompromised) != (got.CompromisedAt != nil) {
			t.Errorf("%s: compromised_at %v", tc.status, got.CompromisedAt)
		}
	}
}
