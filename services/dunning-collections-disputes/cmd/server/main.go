package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/dunning-collections-disputes/internal/config"
	deliveryHTTP "zoikonex/dunning-collections-disputes/internal/delivery/http"
	pgRepo "zoikonex/dunning-collections-disputes/internal/repository/postgres"
	dcUC "zoikonex/dunning-collections-disputes/internal/usecase/dunningcase"
	dispUC "zoikonex/dunning-collections-disputes/internal/usecase/dispute"
	evUC "zoikonex/dunning-collections-disputes/internal/usecase/evidence"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	cfg, err := config.Load()
	if err != nil {
		logger.Error("config load failed", slog.String("error", err.Error()))
		os.Exit(1)
	}

	pool, err := pgxpool.New(context.Background(), cfg.DatabaseURL)
	if err != nil {
		logger.Error("db connect failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	defer pool.Close()

	if err := pool.Ping(context.Background()); err != nil {
		logger.Error("db ping failed", slog.String("error", err.Error()))
		os.Exit(1)
	}

	txMgr := pgRepo.NewTxManager(pool)
	outboxRepo := pgRepo.NewOutboxRepository(pool)
	dunningRepo := pgRepo.NewDunningCaseRepository(pool)
	disputeRepo := pgRepo.NewDisputeRepository(pool)
	evidenceRepo := pgRepo.NewEvidenceRepository(pool)

	dunningUsecase := dcUC.New(dunningRepo, outboxRepo, txMgr)
	disputeUsecase := dispUC.New(disputeRepo, outboxRepo, txMgr)
	evidenceUsecase := evUC.New(evidenceRepo, txMgr)

	// JWT verifier: federates to identity-tenancy's JWKS in production; falls back
	// to a self-signed dev key when IDENTITY_JWKS_URL is unset (P0-1 / ZN-ADR auth).
	verifier, err := deliveryHTTP.NewJWTVerifier(cfg.IdentityJWKSURL)
	if err != nil {
		logger.Error("jwt verifier init failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	if cfg.IdentityJWKSURL == "" {
		logger.Warn("IDENTITY_JWKS_URL not set – running in dev JWT mode; identity-tenancy tokens will NOT verify")
	}

	srv := deliveryHTTP.NewServer(cfg.HTTPAddr, logger, verifier, cfg.AllowedOrigins, dunningUsecase, disputeUsecase, evidenceUsecase)

	// ─── Outbox Relay ──────────────────────────────────────────────────────────
	// Drains committed PENDING events written in the same DB transaction as each
	// state change (transactional outbox, P0-4). Publishing to Kafka is the next
	// step; until then the relay marks events PROCESSED so the table does not grow
	// unbounded and the path is exercised end to end.
	outboxCtx, cancelOutbox := context.WithCancel(context.Background())
	defer cancelOutbox()
	go func() {
		const pollInterval = 5 * time.Second
		const batchSize = 100
		logger.Info("outbox relay started", slog.Duration("poll_interval", pollInterval))
		ticker := time.NewTicker(pollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-outboxCtx.Done():
				logger.Info("outbox relay stopped")
				return
			case <-ticker.C:
				pending, err := outboxRepo.GetPending(outboxCtx, batchSize)
				if err != nil {
					logger.Error("outbox relay: get pending failed", slog.String("error", err.Error()))
					continue
				}
				for _, msg := range pending {
					logger.Info("outbox relay: publishing event",
						slog.String("id", msg.ID),
						slog.String("event_type", msg.EventType),
						slog.String("aggregate_type", msg.AggregateType),
					)
					// TODO: publish to Kafka when the producer is wired (P0-4).
					if err := outboxRepo.MarkProcessed(outboxCtx, msg.ID); err != nil {
						logger.Error("outbox relay: mark processed failed",
							slog.String("id", msg.ID),
							slog.String("error", err.Error()),
						)
					}
				}
			}
		}
	}()

	go func() {
		logger.Info("dunning-collections-disputes starting", slog.String("addr", cfg.HTTPAddr))
		if err := srv.Start(); err != nil && err != http.ErrServerClosed {
			logger.Error("server error", slog.String("error", err.Error()))
			os.Exit(1)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	cancelOutbox()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		logger.Error("graceful shutdown failed", slog.String("error", err.Error()))
	}
	logger.Info("server stopped")
}
