package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/jackc/pgx/v5"
)

func main() {
	dsn := os.Getenv("POSTGRES_DSN")
	if dsn == "" {
		log.Fatal("POSTGRES_DSN environment variable is required")
	}

	sqlFile := os.Args[1]
	content, err := os.ReadFile(sqlFile)
	if err != nil {
		log.Fatalf("failed to read sql file: %v", err)
	}

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		log.Fatalf("failed to connect to database: %v", err)
	}
	defer conn.Close(ctx)

	fmt.Printf("Seeding database using %s...\n", sqlFile)
	_, err = conn.Exec(ctx, string(content))
	if err != nil {
		log.Fatalf("failed to execute sql: %v", err)
	}

	fmt.Println("Seeding completed successfully!")
}
