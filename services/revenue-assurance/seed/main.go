// Command seed applies seed/seed.sql to the database in POSTGRES_DSN via pgx.
//
//	go run ./seed            # from services/revenue-assurance, with .env present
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

	dsn := os.Getenv("POSTGRES_DSN")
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
		{"reconciliation_runs", `SELECT count(*) FROM assurance.reconciliation_runs WHERE tenant_id = '` + tenant + `'`},
		{"leakage_cases", `SELECT count(*) FROM assurance.leakage_cases WHERE tenant_id = '` + tenant + `'`},
		{"assurance_rules", `SELECT count(*) FROM assurance.assurance_rules WHERE tenant_id = '` + tenant + `'`},
	}
	for _, c := range checks {
		var n int
		if err := pool.QueryRow(ctx, c.query).Scan(&n); err != nil {
			fmt.Printf("  %-20s ERROR: %v\n", c.label, err)
			continue
		}
		fmt.Printf("  %-20s %d\n", c.label, n)
	}
}
