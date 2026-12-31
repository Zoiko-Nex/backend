package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	goredis "github.com/redis/go-redis/v9"
	googlegrpc "google.golang.org/grpc"

	"github.com/zoiko/zoikonex/packages/platform/tlsconf"

	"github.com/zoiko/zoikonex/packages/platform/mailer"
	"github.com/zoiko/zoikonex/packages/platform/vaulttoken"
	"zoikonex/identity-tenancy/internal/bootstrap"
	"zoikonex/identity-tenancy/internal/config"
	grpcDelivery "zoikonex/identity-tenancy/internal/delivery/grpc"
	"zoikonex/identity-tenancy/internal/delivery/grpc/pb"
	httpDelivery "zoikonex/identity-tenancy/internal/delivery/http"
	pgstore "zoikonex/identity-tenancy/internal/repository/postgres"
	redisRepo "zoikonex/identity-tenancy/internal/repository/redis"
	"zoikonex/identity-tenancy/internal/repository/transit"
	auditUC "zoikonex/identity-tenancy/internal/usecase/audit"
	authzUC "zoikonex/identity-tenancy/internal/usecase/authorization"
	setupUC "zoikonex/identity-tenancy/internal/usecase/brandsetup"
	identityUC "zoikonex/identity-tenancy/internal/usecase/identity"
	inviteUC "zoikonex/identity-tenancy/internal/usecase/invite"
	mfaUC "zoikonex/identity-tenancy/internal/usecase/mfa"
	resetUC "zoikonex/identity-tenancy/internal/usecase/passwordreset"
	staffUC "zoikonex/identity-tenancy/internal/usecase/staff"
	piiUC "zoikonex/identity-tenancy/internal/usecase/piivault"
	tenantUC "zoikonex/identity-tenancy/internal/usecase/tenant"

	"github.com/zoiko/zoikonex/packages/platform/healthcheck"
	"github.com/zoiko/zoikonex/packages/platform/outboxrelay"
	"github.com/zoiko/zoikonex/packages/platform/telemetry"
	"time"

	"zoikonex/identity-tenancy/internal/domain/audit"
)

func main() {
	// Load .env file
	_ = godotenv.Load()

	// Initialize OpenTelemetry (ZN-ADR-012)
	otelCtx, otelCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer otelCancel()
	shutdownTelemetry, err := telemetry.InitTracer(otelCtx, "identity-tenancy")
	if err != nil {
		slog.Error("failed to initialize OpenTelemetry", slog.String("error", err.Error()))
	} else {
		defer func() {
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer shutdownCancel()
			if err := shutdownTelemetry(shutdownCtx); err != nil {
				slog.Error("failed to shutdown OpenTelemetry", slog.String("error", err.Error()))
			}
		}()
	}

	// ─── Logger ──────────────────────────────────────────────────────────────
	logger := telemetry.SetupLogger("identity-tenancy")
	slog.SetDefault(logger)

	// ─── Config ──────────────────────────────────────────────────────────────
	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("configuration loaded",
		slog.String("grpc_addr", cfg.GRPCAddr),
		slog.String("redis_addr", cfg.RedisAddr),
	)

	// ─── PostgreSQL ──────────────────────────────────────────────────────────
	pool, err := pgxpool.New(context.Background(), cfg.PostgresDSN)
	if err != nil {
		logger.Error("failed to create postgres pool", slog.String("error", err.Error()))
		os.Exit(1)
	}
	defer pool.Close()

	if err := pool.Ping(context.Background()); err != nil {
		logger.Error("postgres ping failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("postgres connected")

	// ─── Redis ───────────────────────────────────────────────────────────────
	var redisClient *goredis.Client
	if redisURL := os.Getenv("REDIS_URL"); redisURL != "" {
		opts, err := goredis.ParseURL(redisURL)
		if err != nil {
			logger.Error("failed to parse REDIS_URL", slog.String("error", err.Error()))
			os.Exit(1)
		}
		redisClient = goredis.NewClient(opts)
	} else {
		redisClient = goredis.NewClient(&goredis.Options{
			Addr:     cfg.RedisAddr,
			Password: cfg.RedisPassword,
			DB:       cfg.RedisDB,
		})
	}

	if err := redisClient.Ping(context.Background()).Err(); err != nil {
		logger.Warn("redis ping failed – cache decorator will bypass L2", slog.String("error", err.Error()))
	} else {
		logger.Info("redis connected")
	}

	// ─── Repositories ────────────────────────────────────────────────────────
	txManager := pgstore.NewTxManager(pool)

	tenantRepo := pgstore.NewTenantRepository(pool)
	userRepo := pgstore.NewUserRepository(pool)
	saRepo := pgstore.NewServiceAccountRepository(pool)
	credRepo := pgstore.NewCredentialRepository(pool)
	outboxRepo := pgstore.NewOutboxRepository(pool)
	auditRepo := pgstore.NewAuditTrailRepository(pool)

	roleRepo := pgstore.NewRoleRepository(pool)
	permRepo := pgstore.NewPermissionRepository(pool)
	policyPG := pgstore.NewAccessPolicyRepository(pool)
	policyRepo := pgstore.NewAccessPolicyCacheDecorator(policyPG, redisClient) // L1+L2 cache
	groupRepo := pgstore.NewGroupRepository(pool)
	inviteRepo := pgstore.NewInviteRepository(pool)

	// ─── Use Cases ───────────────────────────────────────────────────────────
	tenantUsecase := tenantUC.NewTenantUsecase(tenantRepo, outboxRepo, txManager)
	userUsecase := identityUC.NewUserUsecase(userRepo, outboxRepo, txManager)
	credUsecase := identityUC.NewCredentialUsecase(credRepo, outboxRepo, txManager)
	saUsecase := identityUC.NewServiceAccountUsecase(saRepo, outboxRepo, txManager)
	authzUsecase := authzUC.NewAuthorizationUsecase(roleRepo, permRepo, policyRepo, groupRepo, userRepo, saRepo, outboxRepo, txManager)
	auditUsecase := auditUC.NewAuditUsecase(auditRepo, outboxRepo)
	inviteUsecase := inviteUC.NewInviteUsecase(inviteRepo, outboxRepo, txManager)
	mfaUsecase := mfaUC.NewUsecase(pgstore.NewMFARepository(pool), pgstore.NewTenantPolicyRepository(pool), outboxRepo, txManager)

	sessionRepo := redisRepo.NewSessionRepository(redisClient)
	sessionUsecase := identityUC.NewSessionUsecase(sessionRepo, outboxRepo, txManager)

	// ─── Mailer ──────────────────────────────────────────────────────────────
	// Falls back to a log-only mailer when SMTP_HOST is unset (see packages/platform/mailer).
	mailerSvc := mailer.New(mailer.Config{
		Host:        cfg.SMTPHost,
		Port:        cfg.SMTPPort,
		Username:    cfg.SMTPUsername,
		Password:    cfg.SMTPPassword,
		FromAddress: cfg.SMTPFromAddress,
		FromName:    cfg.SMTPFromName,
		UseTLS:      cfg.SMTPUseTLS,
	}, logger)

	// ─── Bootstrap Super-Admin ───────────────────────────────────────────────
	// Opt-in per environment (BOOTSTRAP_SUPERADMIN_ENABLED). Fails closed:
	// if enabled with invalid config, the service refuses to start, mirroring
	// the DSN-validation failure path above.
	if err := bootstrap.ReconcileSuperAdmin(
		context.Background(),
		pool,
		cfg,
		logger,
		txManager,
		userRepo,
		credRepo,
		outboxRepo,
		authzUsecase,
		auditUsecase,
	); err != nil {
		logger.Error("bootstrap superadmin reconciliation failed", slog.String("error", err.Error()))
		os.Exit(1)
	}

	// ─── HTTP REST Gateway Wiring ─────────────────────────────────────────────
	jwtManager, err := httpDelivery.NewJWTManager()
	if err != nil {
		logger.Error("failed to initialize HTTP JWT manager", slog.String("error", err.Error()))
		os.Exit(1)
	}

	httpHandler := httpDelivery.NewHTTPHandler(
		logger,
		jwtManager,
		pool,
		tenantUsecase,
		userUsecase,
		credUsecase,
		saUsecase,
		sessionUsecase,
		authzUsecase,
		auditUsecase,
		userRepo,
		saRepo,
		sessionRepo,
		inviteUsecase,
		mfaUsecase,
		mailerSvc,
		cfg.BootstrapPlatformDomainSuffix,
		cfg.AppBaseURL,
		cfg.InviteTTL,
		cfg.SMTPFromName,
		cfg.PolicyHMACKey,
	)

	httpHandler.SetBrandSetup(setupUC.New(pgstore.NewBrandSetupRepository(pool), outboxRepo, auditUsecase, txManager))

	// ─── Password links ───────────────────────────────────────────────────────
	resets := resetUC.New(resetUC.Deps{Repo: pgstore.NewPasswordResetRepository(pool), Users: userRepo, Creds: credUsecase, MFA: mfaUsecase,
		Sessions: sessionUsecase, Outbox: outboxRepo, Audit: auditUsecase, Tx: txManager, Mail: mailerSvc, MailReady: cfg.SMTPHost != "",
		BaseURL: os.Getenv("APP_BASE_URL"), SetupTTL: cfg.InviteTTL, Logger: logger})
	if !resets.Ready() {
		logger.Warn("password links OFF: set SMTP_HOST and APP_BASE_URL; nobody can reset a password by email")
	}
	defer resets.Wait()
	httpHandler.SetPasswordResets(resets)

	httpHandler.SetNotifications(pgstore.NewNotificationRepository(pool))
	httpHandler.SetStaff(staffUC.New(staffUC.Deps{Users: userRepo, Accounts: userUsecase, Creds: credUsecase, MFA: mfaUsecase,
		Sessions: sessionUsecase, Access: authzUsecase, Audit: auditUsecase, Tx: txManager, Logger: logger}))

	// ─── Personal data vault (ZN-ADR-013) ─────────────────────────────────────
	if cfg.VaultAddr != "" && cfg.PIIVaultToken != "" {
		httpHandler.SetPIIVault(piiUC.New(pgstore.NewPIIVaultRepository(pool), transit.New(cfg.VaultAddr, cfg.PIIVaultToken, nil),
			outboxRepo, auditUsecase, txManager, logger))
		renewCtx, stopRenewal := context.WithCancel(context.Background())
		defer stopRenewal()
		go vaulttoken.NewTokenRenewer(cfg.VaultAddr, cfg.PIIVaultToken, nil, logger).Run(renewCtx)
	} else {
		logger.Warn("personal data vault OFF: set VAULT_ADDR and PII_VAULT_TOKEN; customer contact details cannot be stored or read")
	}

	// ─── Shared Health Check ──────────────────────────────────────────────────
	healthHandler := healthcheck.New("identity-tenancy").
		AddCheck("postgres", healthcheck.Hard, func(ctx context.Context) error {
			return pool.Ping(ctx)
		})

	if redisClient != nil {
		healthHandler.AddCheck("redis", healthcheck.Soft, func(ctx context.Context) error {
			return redisClient.Ping(ctx).Err()
		})
	}

	if len(cfg.KafkaBrokers) > 0 {
		healthHandler.AddCheck("kafka", healthcheck.Soft, func(ctx context.Context) error {
			var dialer net.Dialer
			for _, b := range cfg.KafkaBrokers {
				if b == "" {
					continue
				}
				conn, err := dialer.DialContext(ctx, "tcp", b)
				if err == nil {
					conn.Close()
					return nil
				}
			}
			return fmt.Errorf("failed to connect to any kafka broker")
		})
	}
	httpServer := httpDelivery.NewHTTPServer(cfg, logger, httpHandler, jwtManager, healthHandler)

	// ─── gRPC Server ─────────────────────────────────────────────────────────
	interceptorChain := grpcDelivery.ChainUnaryInterceptors(
		grpcDelivery.RecoveryInterceptor(logger),
		grpcDelivery.LoggingInterceptor(logger),
		grpcDelivery.TenantInterceptor(),
	)

	creds, err := tlsconf.EnvServerConfig()
	if err != nil {
		logger.Error("failed to load gRPC server TLS credentials", slog.String("error", err.Error()))
		os.Exit(1)
	}

	grpcServer := googlegrpc.NewServer(
		googlegrpc.UnaryInterceptor(interceptorChain),
		googlegrpc.Creds(creds),
	)

	// ─── Service Registration ─────────────────────────────────────────────────
	pb.RegisterTenancyServiceServer(grpcServer, grpcDelivery.NewTenancyServer(tenantUsecase))
	pb.RegisterUserServiceServer(grpcServer, grpcDelivery.NewUserServer(userUsecase, credUsecase))
	pb.RegisterCredentialServiceServer(grpcServer, grpcDelivery.NewCredentialServer(credUsecase))
	pb.RegisterMachineIdentityServiceServer(grpcServer, grpcDelivery.NewMachineIdentityServer(saUsecase))
	pb.RegisterAuthorizationAdminServiceServer(grpcServer, grpcDelivery.NewAuthorizationServer(authzUsecase, []byte(cfg.PolicyHMACKey)))
	pb.RegisterAccessEvaluatorServiceServer(grpcServer, grpcDelivery.NewAccessEvaluatorServer(policyRepo))
	pb.RegisterAuditTrailServiceServer(grpcServer, grpcDelivery.NewAuditServer(auditUsecase))

	// ─── Outbox Relay ─────────────────────────────────────────────────────────
	relayAdapter := &outboxRelayAdapter{repo: outboxRepo, pool: pool}
	relay := outboxrelay.New(relayAdapter, cfg.KafkaBrokers, nil, logger)
	relay.SetPollInterval(cfg.OutboxPollInterval)
	relay.SetBatchSize(cfg.OutboxBatchSize)

	outboxCtx, cancelOutbox := context.WithCancel(context.Background())
	defer cancelOutbox()
	go relay.Start(outboxCtx)

	// ─── Net Listener ─────────────────────────────────────────────────────────
	lis, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		logger.Error("failed to open TCP listener",
			slog.String("addr", cfg.GRPCAddr),
			slog.String("error", err.Error()),
		)
		os.Exit(1)
	}

	// ─── Start + Graceful Shutdown ────────────────────────────────────────────
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	// Start gRPC
	go func() {
		logger.Info(fmt.Sprintf("gRPC server listening on %s", cfg.GRPCAddr))
		if err := grpcServer.Serve(lis); err != nil {
			logger.Error("gRPC server terminated with error", slog.String("error", err.Error()))
		}
	}()

	// Start HTTP REST Gateway
	go func() {
		if err := httpServer.Start(); err != nil {
			logger.Error("REST HTTP Gateway terminated with error", slog.String("error", err.Error()))
		}
	}()

	sig := <-quit
	logger.Info("shutdown signal received", slog.String("signal", sig.String()))

	// Graceful shutdown of HTTP server
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.GracefulShutdownTimeout)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("REST HTTP Gateway shutdown error", slog.String("error", err.Error()))
	}
	logger.Info("REST HTTP Gateway stopped gracefully")

	// Graceful shutdown of gRPC server
	grpcServer.GracefulStop()
	logger.Info("gRPC server stopped gracefully")
}

// outboxRelayAdapter adapts the service's outbox repository to the platform outbox relay.
type outboxRelayAdapter struct {
	repo audit.OutboxRepository
	pool *pgxpool.Pool
}

func (a *outboxRelayAdapter) GetPending(ctx context.Context, limit int) ([]outboxrelay.OutboxMessage, error) {
	msgs, err := a.repo.GetPending(ctx, limit)
	if err != nil {
		return nil, err
	}
	res := make([]outboxrelay.OutboxMessage, len(msgs))
	for i, m := range msgs {
		res[i] = outboxrelay.OutboxMessage{
			ID:            m.ID,
			AggregateType: m.AggregateType,
			AggregateID:   m.AggregateID,
			EventType:     m.EventType,
			PayloadJSON:   []byte(m.PayloadJSON),
		}
	}
	return res, nil
}

func (a *outboxRelayAdapter) MarkProcessed(ctx context.Context, id string) error {
	return a.repo.MarkProcessed(ctx, id)
}

func (a *outboxRelayAdapter) MarkFailed(ctx context.Context, id string, reason string) error {
	_, err := a.pool.Exec(ctx, `UPDATE audit.outbox SET status = 'FAILED' WHERE id = $1::uuid`, id)
	return err
}
