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

	srv := deliveryHTTP.NewServer(cfg.HTTPAddr, logger, dunningUsecase, disputeUsecase, evidenceUsecase)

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

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		logger.Error("graceful shutdown failed", slog.String("error", err.Error()))
	}
	logger.Info("server stopped")
}
