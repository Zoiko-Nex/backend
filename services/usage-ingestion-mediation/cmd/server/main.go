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

	"zoikonex/usage-ingestion-mediation/internal/config"
	deliveryHTTP "zoikonex/usage-ingestion-mediation/internal/delivery/http"
	pgRepo "zoikonex/usage-ingestion-mediation/internal/repository/postgres"
	ingestionUC "zoikonex/usage-ingestion-mediation/internal/usecase/ingestion"
	ratingUC "zoikonex/usage-ingestion-mediation/internal/usecase/rating"
	suspenseUC "zoikonex/usage-ingestion-mediation/internal/usecase/suspense"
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

	txMgr       := pgRepo.NewTxManager(pool)
	outboxRepo  := pgRepo.NewOutboxRepository(pool)
	rawRepo     := pgRepo.NewRawRecordRepository(pool)
	normRepo    := pgRepo.NewNormalisedRepository(pool)
	suspRepo    := pgRepo.NewSuspenseRepository(pool)
	ratingRepo  := pgRepo.NewRatingRepository(pool)

	ingestUsecase  := ingestionUC.New(rawRepo, normRepo, suspRepo, outboxRepo, txMgr)
	rateUsecase    := ratingUC.New(normRepo, ratingRepo, outboxRepo, txMgr)
	suspUsecase    := suspenseUC.New(suspRepo, txMgr)

	srv := deliveryHTTP.NewServer(cfg.HTTPAddr, logger, pool, ingestUsecase, rateUsecase, suspUsecase)

	go func() {
		logger.Info("usage-ingestion-mediation starting", slog.String("addr", cfg.HTTPAddr))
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
