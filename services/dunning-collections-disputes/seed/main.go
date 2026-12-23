// Command seed applies seed/seed.sql to the database named by DATABASE_URL
// (POSTGRES_DSN is also accepted for symmetry with the other services).
//
// It reuses the pgx driver the service already depends on, so no local psql is
// required. The \echo verification block at the end of seed.sql is psql-only, so
// this runner executes just the transactional DML above it, then prints its own
// row-count summary.
//
//	go run ./seed            # from services/dunning-collections-disputes, with .env present
//	DATABASE_URL=... go run ./seed
package main

import (
	"context"
	"fmt"
	"github.com/zoiko/zoikonex/packages/platform/configguard"
	"os"
	"strings"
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

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("POSTGRES_DSN")
	}
	if dsn == "" {
		fmt.Fprintln(os.Stderr, "DATABASE_URL is not set (put it in .env or the environment)")
		os.Exit(1)
	}

	sqlBytes, err := os.ReadFile("seed/seed.sql")
	if err != nil {
		sqlBytes, err = os.ReadFile("seed.sql")
		if err != nil {
			fmt.Fprintf(os.Stderr, "could not read seed.sql: %v\n", err)
			os.Exit(1)
		}
	}

	// Strip the psql-only verification block (everything from the first \echo on).
	sql := string(sqlBytes)
	if i := strings.Index(sql, "\\echo"); i >= 0 {
		sql = sql[:i]
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to connect: %v\n", err)
		os.Exit(1)
	}
	defer pool.Close()

	if _, err := pool.Exec(ctx, sql); err != nil {
		fmt.Fprintf(os.Stderr, "seed failed: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("✔ Seed applied successfully. Verifying row counts...")

	const tenant = "1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d"
	checks := []struct{ label, query string }{
		{"cases", `SELECT count(*) FROM dunning.cases WHERE tenant_id = '` + tenant + `'`},
		{"disputes", `SELECT count(*) FROM dunning.disputes WHERE tenant_id = '` + tenant + `'`},
	}
	for _, c := range checks {
		var n int
		if err := pool.QueryRow(ctx, c.query).Scan(&n); err != nil {
			fmt.Printf("  %-12s ERROR: %v\n", c.label, err)
			continue
		}
		fmt.Printf("  %-12s %d\n", c.label, n)
	}
}
