// Package bootstrap reconciles a single platform-level super-admin account
// from environment-configured credentials on every service startup.
//
// It is opt-in (BOOTSTRAP_SUPERADMIN_ENABLED), idempotent, and safe to run
// concurrently on every pod/replica boot: a Postgres advisory transaction
// lock serializes concurrent reconciliations, and the reconcile itself is a
// plain check-then-act (GetByEmail, then create-or-rotate) inside that same
// transaction.
//
// It will:
//   - create the super-admin user + credential + role binding if they don't exist
//   - rotate the stored password hash if the env password no longer matches it
//
// It will NEVER:
//   - delete, suspend, or reactivate the account
//   - log the plaintext password
//
// Reactivating a Suspended/Terminated super-admin is a deliberate exclusion:
// that must be a governed action, not a side effect of a service restart.
package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"zoikonex/identity-tenancy/internal/config"
	"zoikonex/identity-tenancy/internal/domain/audit"
	"zoikonex/identity-tenancy/internal/domain/authorization"
	"zoikonex/identity-tenancy/internal/domain/user"
	"zoikonex/identity-tenancy/internal/repository/postgres"
	auditUC "zoikonex/identity-tenancy/internal/usecase/audit"
	authzUC "zoikonex/identity-tenancy/internal/usecase/authorization"
)

const (
	// Fixed advisory-lock key scoped to this reconciliation job. Any nonzero
	// bigint works; it only needs to be stable and unique within this
	// service's advisory-lock keyspace so concurrent replica boots serialize
	// on it instead of racing to double-create the super-admin row.
	advisoryLockKey int64 = 7_27_2001

	// Well-known, non-secret system-actor id attributed to audit rows
	// written by this startup job (nobody "logs in" to run it).
	systemActorID = "00000000-0000-4000-8000-0000000000b0"

	minPasswordLength = 12
)

var emailRegex = regexp.MustCompile(`^[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$`)

// ReconcileSuperAdmin creates or rotates the platform super-admin account
// described by cfg. It is a no-op (returns nil immediately) if bootstrap is
// disabled. Callers must treat any non-nil error as fatal at boot (fail
// closed), mirroring the existing DSN-validation failure path in main.go.
func ReconcileSuperAdmin(
	ctx context.Context,
	pool *pgxpool.Pool,
	cfg config.Config,
	logger *slog.Logger,
	txManager postgres.TxManager,
	userRepo user.UserRepository,
	credRepo user.CredentialRepository,
	outboxRepo audit.OutboxRepository,
	authzUsecase authzUC.AuthorizationUsecase,
	auditUsecase auditUC.AuditUsecase,
) error {
	if !cfg.BootstrapSuperAdminEnabled {
		logger.Info("bootstrap superadmin disabled")
		return nil
	}

	if err := validateConfig(cfg); err != nil {
		return fmt.Errorf("bootstrap superadmin config invalid: %w", err)
	}

	return txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		db := postgres.GetQueryer(ctx, pool)

		// Serialize concurrent replica boots for the duration of this
		// transaction. Auto-released on commit/rollback.
		if _, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, advisoryLockKey); err != nil {
			return fmt.Errorf("failed to acquire bootstrap advisory lock: %w", err)
		}

		// Resolve the platform tenant/brand by their stable business keys
		// (migrations/000009 creates them with DB-generated UUIDs — nothing
		// is hardcoded). This lookup must run BEFORE the RLS session
		// variable is set below: tenancy.tenants' RLS policy filters on
		// id = app.current_tenant_id, and we don't know that id yet.
		tenantID, brandID, err := resolvePlatformTenant(ctx, db, cfg.BootstrapPlatformDomainSuffix, cfg.BootstrapPlatformBrandCode)
		if err != nil {
			return err
		}

		// RLS on tenancy.tenants / identity.users filters on this session
		// variable (migrations/000008_enable_rls.up.sql). set_config with
		// is_local=true behaves like SET LOCAL but is parameterizable.
		if _, err := db.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tenantID); err != nil {
			return fmt.Errorf("failed to set RLS tenant context: %w", err)
		}

		existing, err := userRepo.GetByEmail(ctx, tenantID, cfg.BootstrapSuperAdminEmail)
		if err != nil {
			return fmt.Errorf("failed to look up bootstrap superadmin: %w", err)
		}

		if existing == nil {
			return createSuperAdmin(ctx, cfg, logger, tenantID, brandID, userRepo, credRepo, outboxRepo, authzUsecase, auditUsecase)
		}
		return reconcileExistingSuperAdmin(ctx, cfg, logger, tenantID, existing, credRepo, auditUsecase)
	})
}

// resolvePlatformTenant looks up the platform tenant and brand ids by their
// stable business keys (domain_suffix, code_name) rather than by a
// hardcoded UUID. Returns a clear, actionable error if migration 000009
// hasn't been applied yet.
func resolvePlatformTenant(ctx context.Context, db postgres.Queryer, domainSuffix, brandCode string) (tenantID, brandID string, err error) {
	err = db.QueryRow(ctx, `
		SELECT t.id, b.id
		  FROM tenancy.tenants t
		  JOIN tenancy.brands b ON b.tenant_id = t.id
		 WHERE LOWER(t.domain_suffix) = LOWER($1)
		   AND LOWER(b.code_name) = LOWER($2)
	`, domainSuffix, brandCode).Scan(&tenantID, &brandID)
	if err != nil {
		return "", "", fmt.Errorf(
			"platform tenant %q / brand %q not found — apply migrations/000009_bootstrap_platform_tenant.up.sql before enabling BOOTSTRAP_SUPERADMIN_ENABLED: %w",
			domainSuffix, brandCode, err,
		)
	}
	return tenantID, brandID, nil
}

func validateConfig(cfg config.Config) error {
	if !emailRegex.MatchString(strings.TrimSpace(cfg.BootstrapSuperAdminEmail)) {
		return errors.New("BOOTSTRAP_SUPERADMIN_EMAIL must be set to a valid email address")
	}
	if len(cfg.BootstrapSuperAdminPassword) < minPasswordLength {
		return fmt.Errorf("BOOTSTRAP_SUPERADMIN_PASSWORD must be at least %d characters", minPasswordLength)
	}
	if strings.TrimSpace(cfg.BootstrapPlatformDomainSuffix) == "" {
		return errors.New("BOOTSTRAP_PLATFORM_DOMAIN_SUFFIX must not be empty")
	}
	if strings.TrimSpace(cfg.BootstrapPlatformBrandCode) == "" {
		return errors.New("BOOTSTRAP_PLATFORM_BRAND_CODE must not be empty")
	}
	return nil
}

func createSuperAdmin(
	ctx context.Context,
	cfg config.Config,
	logger *slog.Logger,
	tenantID string,
	brandID string,
	userRepo user.UserRepository,
	credRepo user.CredentialRepository,
	outboxRepo audit.OutboxRepository,
	authzUsecase authzUC.AuthorizationUsecase,
	auditUsecase auditUC.AuditUsecase,
) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(cfg.BootstrapSuperAdminPassword), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("failed to hash bootstrap superadmin password: %w", err)
	}

	// 1. Register the user (Registered state, no credential yet — mirrors
	//    the identity.users nullable-credential_id onboarding sequence used
	//    by seed/seed.sql).
	usr := &user.User{}
	registeredEvent, err := usr.Register(uuid.New().String(), tenantID, brandID, cfg.BootstrapSuperAdminEmail, cfg.BootstrapSuperAdminFullName)
	if err != nil {
		return fmt.Errorf("failed to construct bootstrap superadmin user: %w", err)
	}
	if err := userRepo.Create(ctx, usr); err != nil {
		return fmt.Errorf("failed to create bootstrap superadmin user: %w", err)
	}
	if err := publishOutbox(ctx, outboxRepo, "User", usr.ID, registeredEvent.EventType, registeredEvent); err != nil {
		return err
	}

	// 2. Bind a credential to the new identity.
	auth := &user.Authenticator{}
	credEvent, err := auth.Bind(uuid.New().String(), usr.ID, string(hash), "")
	if err != nil {
		return fmt.Errorf("failed to construct bootstrap superadmin credential: %w", err)
	}
	if err := credRepo.Create(ctx, auth); err != nil {
		return fmt.Errorf("failed to create bootstrap superadmin credential: %w", err)
	}
	if err := publishOutbox(ctx, outboxRepo, "Credential", auth.ID, credEvent.EventType, credEvent); err != nil {
		return err
	}

	// 3. Activate the user now that a credential exists.
	activatedEvent, err := usr.Activate(auth.ID)
	if err != nil {
		return fmt.Errorf("failed to activate bootstrap superadmin user: %w", err)
	}
	if err := userRepo.Update(ctx, usr); err != nil {
		return fmt.Errorf("failed to persist bootstrap superadmin activation: %w", err)
	}
	if err := publishOutbox(ctx, outboxRepo, "User", usr.ID, activatedEvent.EventType, activatedEvent); err != nil {
		return err
	}

	// 4. Bind the super_admin role via the same mechanism this service uses
	//    everywhere else to bind a role to a subject: a signed AccessPolicy
	//    (see internal/domain/authorization/authorization.go, GetBySubject).
	wildcardRule := []authorization.PolicyRule{
		{
			Effect:          "allow",
			ActionPattern:   "*",
			ResourcePattern: "*",
		},
	}
	if err := authzUsecase.CreatePolicy(ctx, uuid.New().String(), tenantID, "Bootstrap-SuperAdmin-Full-Access", "User", usr.ID, wildcardRule, []byte(cfg.PolicyHMACKey)); err != nil {
		return fmt.Errorf("failed to bind super_admin access policy to bootstrap user: %w", err)
	}

	// 5. Evidence trail. Never include the password.
	payload, err := json.Marshal(map[string]string{
		"email":   cfg.BootstrapSuperAdminEmail,
		"user_id": usr.ID,
		"action":  "bootstrap_superadmin_created",
	})
	if err != nil {
		return fmt.Errorf("failed to marshal bootstrap audit payload: %w", err)
	}
	if _, err := auditUsecase.CreateAuditTrail(ctx, uuid.New().String(), tenantID, "bootstrap_superadmin_created", systemActorID, "System", "", "bootstrap", string(payload)); err != nil {
		return fmt.Errorf("failed to write bootstrap superadmin audit record: %w", err)
	}

	logger.Info("bootstrap superadmin created", slog.String("email", cfg.BootstrapSuperAdminEmail), slog.String("user_id", usr.ID))
	return nil
}

// bootstrapHistory is how many earlier passwords are compared at startup.
const bootstrapHistory = 200

func reconcileExistingSuperAdmin(
	ctx context.Context,
	cfg config.Config,
	logger *slog.Logger,
	tenantID string,
	existing *user.User,
	credRepo user.CredentialRepository,
	auditUsecase auditUC.AuditUsecase,
) error {
	if existing.Status != user.UserStateActive {
		logger.Warn("bootstrap superadmin exists but is not Active; not reactivating automatically",
			slog.String("email", existing.Email),
			slog.String("status", existing.Status),
		)
	}

	if existing.CredentialID == "" {
		return fmt.Errorf("bootstrap superadmin user %s has no linked credential; refusing to guess one", existing.ID)
	}

	cred, err := credRepo.GetByID(ctx, existing.CredentialID)
	if err != nil {
		return fmt.Errorf("failed to load bootstrap superadmin credential: %w", err)
	}
	if cred == nil {
		return fmt.Errorf("bootstrap superadmin credential %s referenced by user %s does not exist", existing.CredentialID, existing.ID)
	}

	if bcrypt.CompareHashAndPassword([]byte(cred.PasswordHash), []byte(cfg.BootstrapSuperAdminPassword)) == nil {
		logger.Debug("superadmin credentials unchanged", slog.String("email", existing.Email))
		return nil
	}

	// The owner may have changed it since, with a reset link. The configured
	// password is then one of the earlier ones, and must not come back.
	earlier, err := credRepo.GetPasswordHistory(ctx, cred.ID, bootstrapHistory)
	if err != nil {
		return fmt.Errorf("failed to read bootstrap superadmin password history: %w", err)
	}
	for _, h := range earlier {
		if bcrypt.CompareHashAndPassword([]byte(h.PasswordHash), []byte(cfg.BootstrapSuperAdminPassword)) == nil {
			logger.Info("superadmin password was changed after the configured one; leaving it", slog.String("user_id", existing.ID))
			return nil
		}
	}

	newHash, err := bcrypt.GenerateFromPassword([]byte(cfg.BootstrapSuperAdminPassword), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("failed to hash rotated bootstrap superadmin password: %w", err)
	}

	previous := cred.PasswordHash
	if err := cred.UpdatePassword(string(newHash)); err != nil {
		return fmt.Errorf("failed to rotate bootstrap superadmin password: %w", err)
	}
	if err := credRepo.Update(ctx, cred); err != nil {
		return fmt.Errorf("failed to persist rotated bootstrap superadmin password: %w", err)
	}
	if err := credRepo.AddPasswordHistory(ctx, &user.PasswordHistory{
		AuthenticatorID: cred.ID,
		PasswordHash:    previous,
	}); err != nil {
		return fmt.Errorf("failed to record bootstrap superadmin password history: %w", err)
	}

	payload, err := json.Marshal(map[string]string{
		"email":   existing.Email,
		"user_id": existing.ID,
		"action":  "bootstrap_superadmin_password_rotated",
	})
	if err != nil {
		return fmt.Errorf("failed to marshal bootstrap audit payload: %w", err)
	}
	if _, err := auditUsecase.CreateAuditTrail(ctx, uuid.New().String(), tenantID, "bootstrap_superadmin_password_rotated", systemActorID, "System", "", "bootstrap", string(payload)); err != nil {
		return fmt.Errorf("failed to write bootstrap superadmin rotation audit record: %w", err)
	}

	logger.Info("bootstrap superadmin password rotated", slog.String("email", existing.Email), slog.String("user_id", existing.ID))
	return nil
}

// publishOutbox mirrors the outbox-write shape used by every usecase in
// this service (transactional outbox, same DB transaction as the state
// change — CLAUDE.md P0-4).
func publishOutbox(ctx context.Context, outboxRepo audit.OutboxRepository, aggregateType, aggregateID, eventType string, event any) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("failed to marshal %s outbox payload: %w", eventType, err)
	}

	return outboxRepo.Create(ctx, &audit.Outbox{
		AggregateType: aggregateType,
		AggregateID:   aggregateID,
		EventType:     eventType,
		PayloadJSON:   string(payload),
		Status:        "PENDING",
	})
}
