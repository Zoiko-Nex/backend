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

// The super-admin override is stored on each stage, and the database accepts a
// maker as checker only when the reason is recorded.
func TestActivationOverrideRoundTripAndConstraint(t *testing.T) {
	pool := testPool(t)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	connector := createTestConnector(t, pool, tenant)
	repo := NewActivationRepository(pool)

	now := time.Now().UTC()
	a := &onboarding.Activation{
		ActivationID: uuid.NewString(), ConnectorID: connector, TenantID: tenant, Environment: onboarding.EnvSandbox,
		MakerIdentity: "admin@x", MakerAt: now, QualificationStatus: onboarding.QualPending, State: onboarding.ActDraft,
		CreatedAt: now, UpdatedAt: now, Version: 1,
	}
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := repo.AddApproval(ctx, &onboarding.Approval{
		ActivationID: a.ActivationID, TenantID: tenant, ApprovalRole: onboarding.ApprovalOperational,
		ApproverIdentity: "admin@x", Decision: "APPROVED", Override: "solo run on dev", DecidedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	// Maker as checker without a reason: refused by the constraint.
	a.CheckerIdentity, a.CheckedAt, a.State = "ADMIN@x", &now, onboarding.ActActivated
	if err := repo.Update(ctx, a); err == nil {
		t.Fatal("maker activated without an override reason")
	}
	// With the reason: accepted and read back.
	a.QualificationOverride, a.CheckerOverride = "solo qualification", "solo activation"
	if err := repo.Update(ctx, a); err != nil {
		t.Fatalf("override update: %v", err)
	}
	got, err := repo.GetByID(ctx, a.ActivationID)
	if err != nil {
		t.Fatal(err)
	}
	if got.QualificationOverride != "solo qualification" || got.CheckerOverride != "solo activation" ||
		len(got.Approvals) != 1 || got.Approvals[0].Override != "solo run on dev" {
		t.Fatalf("round trip: %q %q %+v", got.QualificationOverride, got.CheckerOverride, got.Approvals)
	}
}
