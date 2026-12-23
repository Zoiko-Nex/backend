package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/zoiko/zoikonex/packages/platform/configguard"
	"log"
	"net/http"
	"os"
	"strings"
)

const baseURL = "http://localhost:8085"
const tenantID = "10000000-0000-0000-0000-000000000001"

var authToken string

func main() {
	if err := configguard.RequireDevEnvironment(os.Getenv("APP_ENV")); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	authToken = getDevToken()

	post("/v1/balance-accounts", map[string]any{
		"brand_id":        "20000000-0000-0000-0000-000000000001",
		"subscriber_id":   "30000000-0000-0000-0000-000000000001",
		"account_id":      "40000000-0000-0000-0000-000000000001",
		"customer_id":     "50000000-0000-0000-0000-000000000001",
		"currency_code":   "USD",
		"initial_balance": 10000,
	}, 201, "balance account")

	// The charge is computed from the catalogue, so this needs product
	// 70000000-...0001 to have a USAGE_BASED price rule in USD for BYTES and
	// account 40000000-...0001 to have a jurisdiction in customer-account.
	// Without them it logs a WARN (404 / 422) and nothing is rated.
	post("/v1/postpaid/rate", map[string]any{
		"brand_id":            "20000000-0000-0000-0000-000000000001",
		"normalised_usage_id": "60000000-0000-0000-0000-000000000001",
		"raw_record_id":       "65000000-0000-0000-0000-000000000001",
		"subscriber_id":       "30000000-0000-0000-0000-000000000001",
		"account_id":          "40000000-0000-0000-0000-000000000001",
		"customer_id":         "50000000-0000-0000-0000-000000000001",
		"product_id":          "70000000-0000-0000-0000-000000000001",
		"catalog_version_id":  "v1.0",
		"bill_cycle_id":       "90000000-0000-0000-0000-000000000001",
		"currency_code":       "USD",
		"usage_type":          "DATA",
		"quantity":            "10485760",
		"quantity_unit":       "BYTES",
		"usage_occurred_at":   "2026-06-19T00:00:00Z",
		"evidence_id":         "80000000-0000-0000-0000-000000000001",
	}, 200, "postpaid rated charge")

	fmt.Println("Seed complete.")
}

// getDevToken reads the bearer token from TOKEN: a JWT from an
// identity-tenancy login with rating:write (or tenant admin). The service no
// longer mints its own tokens.
func getDevToken() string {
	t := strings.TrimSpace(os.Getenv("TOKEN"))
	if t == "" {
		fmt.Fprintln(os.Stderr, "ERROR: set TOKEN to a JWT from identity-tenancy (POST /oauth/v1/token)")
		os.Exit(1)
	}
	return t
}

func post(path string, body any, expectStatus int, label string) {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, baseURL+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-ID", tenantID)
	req.Header.Set("Authorization", "Bearer "+authToken)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR %s: %v\n", label, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != expectStatus {
		log.Printf("WARN %s: got %d, expected %d", label, resp.StatusCode, expectStatus)
		return
	}
	fmt.Printf("  ✓ %s\n", label)
}
