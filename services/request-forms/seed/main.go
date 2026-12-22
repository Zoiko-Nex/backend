// Command seed applies seed/seed.sql to the database named by POSTGRES_DSN.
//
// It reuses the pgx driver the service already depends on so the seed can be
// applied without a local `psql` install.
//
//	go run ./seed            # from services/request-forms, with .env present
//	POSTGRES_DSN=... go run ./seed
package main

import (
	"context"
	"fmt"
	"github.com/zoiko/zoikonex/packages/platform/configguard"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
)

func main() {
	_ = godotenv.Load()

	if err := configguard.RequireDevEnvironment(os.Getenv("APP_ENV")); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	dsn := os.Getenv("POSTGRES_DSN")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		fmt.Fprintln(os.Stderr, "POSTGRES_DSN (or DATABASE_URL) must be set")
		os.Exit(1)
	}

	sqlBytes, err := os.ReadFile("seed/seed.sql")
	if err != nil {
		// Allow running from within the seed/ directory too.
		sqlBytes, err = os.ReadFile("seed.sql")
		if err != nil {
			fmt.Fprintf(os.Stderr, "failed to read seed.sql: %v\n", err)
			os.Exit(1)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to connect: %v\n", err)
		os.Exit(1)
	}
	defer pool.Close()

	if _, err := pool.Exec(ctx, string(sqlBytes)); err != nil {
		fmt.Fprintf(os.Stderr, "seed failed: %v\n", err)
		os.Exit(1)
	}

	var count int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM request_forms.demo_requests`).Scan(&count); err != nil {
		fmt.Fprintf(os.Stderr, "verification query failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("seed applied: request_forms.demo_requests now has %d rows\n", count)
}
