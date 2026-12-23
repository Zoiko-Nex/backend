// Command seed applies seed/seed.sql to the database named by POSTGRES_DSN.
//
// It exists so the seed can be applied without a local `psql` install — it
// reuses the pgx driver the service already depends on. The \echo / verification
// block at the end of seed.sql is psql-only, so this runner executes just the
// transactional DDL/DML above it and then prints its own row-count summary.
//
//	go run ./seed            # from services/customer-account, with .env present
//	POSTGRES_DSN=... go run ./seed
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
		// Allow running from inside the seed/ directory too.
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
	checks := []struct {
		label, query string
	}{
		{"parties", `SELECT count(*) FROM customer.parties WHERE tenant_id = '` + tenant + `'`},
		{"customers", `SELECT count(*) FROM customer.customers WHERE tenant_id = '` + tenant + `'`},
		{"accounts", `SELECT count(*) FROM customer.accounts WHERE tenant_id = '` + tenant + `'`},
		{"contact_methods", `SELECT count(*) FROM customer.contact_methods WHERE party_id IN ('aa000001-0000-4000-8000-000000000001','aa000002-0000-4000-8000-000000000002')`},
		{"addresses", `SELECT count(*) FROM customer.addresses WHERE party_id IN ('aa000001-0000-4000-8000-000000000001','aa000002-0000-4000-8000-000000000002')`},
		{"relationships", `SELECT count(*) FROM customer.customer_relationships WHERE source_customer_id = 'cc000002-0000-4000-8000-000000000002'`},
		{"preferences", `SELECT count(*) FROM customer.customer_preferences WHERE customer_id IN ('cc000001-0000-4000-8000-000000000001','cc000002-0000-4000-8000-000000000002')`},
	}

	for _, c := range checks {
		var n int
		if err := pool.QueryRow(ctx, c.query).Scan(&n); err != nil {
			fmt.Printf("  %-18s ERROR: %v\n", c.label, err)
			continue
		}
		fmt.Printf("  %-18s %d\n", c.label, n)
	}
}
