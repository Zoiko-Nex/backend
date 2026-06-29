package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"
)

type healthResponse struct {
	Status  string                 `json:"status"`
	Service string                 `json:"service"`
	Checks  map[string]checkResult `json:"checks"`
}

type checkResult struct {
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

func TestAllServicesHealth(t *testing.T) {
	defaultServices := map[string]string{
		"identity-tenancy":              "http://localhost:8080",
		"customer-account":              "http://localhost:8081",
		"product-catalogue-commercial":  "http://localhost:8082",
		"order-management-provisioning": "http://localhost:8083",
		"finance-fabric-ledger":         "http://localhost:8084",
		"rating-charging":               "http://localhost:8085",
		"partner-settlement":            "http://localhost:8086",
		"revenue-assurance":             "http://localhost:8087",
		"usage-ingestion-mediation":     "http://localhost:8088",
		"tax-jurisdiction":              "http://localhost:8089",
		"fraud-risk":                    "http://localhost:8090",
		"custmr-lfc-kyc":                "http://localhost:8091",
		"billing-invoice":               "http://localhost:8092",
		"evidence-ledger":               "http://localhost:8093",
		"dunning-collections-disputes":  "http://localhost:8095",
		"payments":                      "http://localhost:8096",
		"integration-ecosystem":         "http://localhost:8097",
		"reporting-regulatory":          "http://localhost:8098",
	}

	client := &http.Client{
		Timeout: 5 * time.Second,
	}

	for name, defaultURL := range defaultServices {
		t.Run(name, func(t *testing.T) {
			url := os.Getenv(fmt.Sprintf("%s_URL", name))
			if url == "" {
				url = defaultURL
			}
			url = url + "/health"

			req, err := http.NewRequest("GET", url, nil)
			if err != nil {
				t.Fatalf("failed to create request: %v", err)
			}

			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("failed to reach service health endpoint: %v", err)
			}
			defer resp.Body.Close()

			// Healthcheck spec yields 200 (healthy/degraded) or 503 (unhealthy)
			if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("unexpected status code: %d", resp.StatusCode)
			}

			var hr healthResponse
			if err := json.NewDecoder(resp.Body).Decode(&hr); err != nil {
				t.Fatalf("failed to decode JSON response: %v", err)
			}

			if hr.Service != name {
				t.Errorf("expected service name %q, got %q", name, hr.Service)
			}

			if hr.Status == "" {
				t.Error("health status cannot be empty")
			}

			if hr.Checks == nil {
				t.Error("health checks map cannot be nil")
			}
		})
	}
}
