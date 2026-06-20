package main

import (
	"context"
	"log"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zoiko/zoikonex/services/ai-decision-intelligence/internal/delivery/http"
	"github.com/zoiko/zoikonex/services/ai-decision-intelligence/internal/repository/postgres"
	"github.com/zoiko/zoikonex/services/ai-decision-intelligence/internal/usecase/recommendation"
)

func main() {
	// 1. Configuration
	dsn := os.Getenv("POSTGRES_DSN")
	if dsn == "" {
		dsn = "postgres://postgres:postgres@localhost:5432/zoikonex_ai?sslmode=disable"
	}

	// 2. Database Connectivity (Autonomous Pool)
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		log.Fatalf("Unable to connect to database: %v\n", err)
	}
	defer pool.Close()

	// 3. Layer Initialization (Standard Architecture)
	store := postgres.NewStore(pool)
	recoRepo := postgres.NewRecommendationRepository(store)
	outboxRepo := postgres.NewOutboxRepository(store)
	
	recoUsecase := recommendation.NewUsecase(recoRepo, outboxRepo, store)
	
	handler := http.NewHandler(recoUsecase)
	server := http.NewServer(handler)

	// 4. Start Entry Point
	if err := server.Run(":8096"); err != nil {
		log.Fatalf("Server failed: %v", err)
	}
}
