package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
)

const baseURL = "http://localhost:8085"
const tenantID = "10000000-0000-0000-0000-000000000001"

var authToken string

func main() {
	authToken = getDevToken()

	post("/v1/balance-accounts", map[string]any{
		"brand_id":        "20000000-0000-0000-0000-000000000001",
		"subscriber_id":   "30000000-0000-0000-0000-000000000001",
		"account_id":      "40000000-0000-0000-0000-000000000001",
		"customer_id":     "50000000-0000-0000-0000-000000000001",
		"currency_code":   "USD",
		"initial_balance": 10000,
	}, 201, "balance account")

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
		"amount_minor_units":  2500,
		"currency_code":       "USD",
		"usage_type":          "DATA",
		"quantity":            "10485760",
		"quantity_unit":       "BYTES",
		"usage_occurred_at":   "2026-06-19T00:00:00Z",
		"evidence_id":         "80000000-0000-0000-0000-000000000001",
	}, 200, "postpaid rated charge")

	fmt.Println("Seed complete.")
}

func getDevToken() string {
	resp, err := http.Get(baseURL + "/v1/dev/token")
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR dev token: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "ERROR dev token: got %d\n", resp.StatusCode)
		os.Exit(1)
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		fmt.Fprintf(os.Stderr, "ERROR dev token decode: %v\n", err)
		os.Exit(1)
	}
	return out.Token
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
