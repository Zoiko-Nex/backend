// Command seed applies seed/seed.sql to the database named by POSTGRES_DSN.
//
// It exists so the seed can be applied without a local `psql` install — it
// reuses the pgx driver the service already depends on. The \echo / verification
// block at the end of seed.sql is psql-only, so this runner executes just the
// transactional DDL/DML above it and then prints its own row-count summary.
//
//	go run ./seed            # from services/integration-ecosystem, with .env present
//	POSTGRES_DSN=... go run ./seed
package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
)

func main() {
	_ = godotenv.Load()

	// The seed is demo data (an "Acme Telecom" tenant, sample connectors and
	// DLQ records). It must never reach a real database, so it runs only when
	// APP_ENV explicitly names a dev/test environment; unset counts as
	// production, the same rule config.IntegrationEnvironment applies.
	switch strings.ToLower(strings.TrimSpace(os.Getenv("APP_ENV"))) {
	case "development", "dev", "local", "test", "sandbox":
	default:
		fmt.Fprintf(os.Stderr, "refusing to load demo seed data: APP_ENV=%q is not a dev/test environment\n", os.Getenv("APP_ENV"))
		os.Exit(1)
	}

	dsn := os.Getenv("POSTGRES_DSN")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		fmt.Fprintln(os.Stderr, "POSTGRES_DSN is not set (put it in .env or the environment)")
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
		{"connectors", `SELECT count(*) FROM integration.connectors WHERE tenant_id = '` + tenant + `'`},
		{"dlq_records", `SELECT count(*) FROM integration.dlq_records WHERE tenant_id = '` + tenant + `'`},
		// One Nexus connector and connection in each MVNO tenant, none in Acme.
		{"nexus/zoiko-usa", `SELECT count(*) FROM integration.integration_connections WHERE tenant_id = 'a1000000-0000-4000-8000-000000000001'`},
		{"nexus/driverx", `SELECT count(*) FROM integration.integration_connections WHERE tenant_id = 'a1000000-0000-4000-8000-000000000002'`},
	}
	for _, c := range checks {
		var n int
		if err := pool.QueryRow(ctx, c.query).Scan(&n); err != nil {
			fmt.Printf("  %-14s ERROR: %v\n", c.label, err)
			continue
		}
		fmt.Printf("  %-14s %d\n", c.label, n)
	}
}
