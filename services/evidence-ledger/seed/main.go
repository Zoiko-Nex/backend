// Evidence Ledger seed — inserts deterministic dev chain records via HTTP API.
//
// Records are appended in sequence to build a verifiable chain:
//   1. Invoice created       (billing-invoice)
//   2. Payment captured      (payment-processing)
//   3. KYC approval          (kyc-onboarding)
//   4. Export signed         (reporting-regulatory)
//   5. Charge rated          (billing-rating)
//
// Run:
//   BASE_URL=http://localhost:8093 go run ./seed
//   (defaults to http://localhost:8093)
//
// Auth: calls GET /v1/dev/token first; requires dev mode (no IDENTITY_JWKS_URL).
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	baseURL := os.Getenv("BASE_URL")
	if baseURL == "" {
		baseURL = "http://localhost:8093"
	}

	// Obtain dev token
	token, err := getDevToken(baseURL)
	if err != nil {
		logger.Error("get dev token failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("dev token obtained", slog.String("prefix", token[:min(40, len(token))]+"…"))

	now := time.Now().UTC()

	type evidenceReq struct {
		AggregateType       string      `json:"aggregate_type"`
		AggregateID         string      `json:"aggregate_id"`
		ProducerService     string      `json:"producer_service"`
		EventID             string      `json:"event_id"`
		OccurredAt          time.Time   `json:"occurred_at"`
		JurisdictionCode    string      `json:"jurisdiction_code"`
		DataResidencyRegion string      `json:"data_residency_region"`
		PolicyVersionID     string      `json:"policy_version_id"`
		Payload             interface{} `json:"payload"`
	}

	fixtures := []evidenceReq{
		{
			AggregateType:       "Invoice",
			AggregateID:         "10000000-0000-0000-0001-000000000001",
			ProducerService:     "billing-invoice",
			EventID:             "e0000001-0000-4000-8000-000000000001",
			OccurredAt:          now.Add(-5 * 24 * time.Hour),
			JurisdictionCode:    "GBR",
			DataResidencyRegion: "eu-west-2",
			PolicyVersionID:     "policy/billing/v1.2",
			Payload: map[string]any{
				"invoice_id": "INV-2026-001",
				"amount":     15000,
				"currency":   "GBP",
				"status":     "ISSUED",
				"tenant_id":  "10000000-0000-0000-0000-000000000001",
			},
		},
		{
			AggregateType:       "Payment",
			AggregateID:         "10000000-0000-0000-0002-000000000001",
			ProducerService:     "payment-processing",
			EventID:             "e0000002-0000-4000-8000-000000000002",
			OccurredAt:          now.Add(-4 * 24 * time.Hour),
			JurisdictionCode:    "GBR",
			DataResidencyRegion: "eu-west-2",
			PolicyVersionID:     "policy/payments/v2.0",
			Payload: map[string]any{
				"payment_id":  "PAY-2026-001",
				"invoice_id":  "INV-2026-001",
				"amount":      15000,
				"currency":    "GBP",
				"method":      "BANK_TRANSFER",
				"status":      "CAPTURED",
			},
		},
		{
			AggregateType:       "KYCApproval",
			AggregateID:         "10000000-0000-0000-0003-000000000001",
			ProducerService:     "kyc-onboarding",
			EventID:             "e0000003-0000-4000-8000-000000000003",
			OccurredAt:          now.Add(-3 * 24 * time.Hour),
			JurisdictionCode:    "NGA",
			DataResidencyRegion: "af-south-1",
			PolicyVersionID:     "policy/kyc/v3.1",
			Payload: map[string]any{
				"kyc_id":       "KYC-2026-001",
				"customer_id":  "CUST-0001",
				"level":        "ENHANCED",
				"approved_by":  "compliance-engine-v2",
				"jurisdiction": "NGA",
			},
		},
		{
			AggregateType:       "RegulatoryExport",
			AggregateID:         "10000000-0000-0000-0004-000000000001",
			ProducerService:     "reporting-regulatory",
			EventID:             "e0000004-0000-4000-8000-000000000004",
			OccurredAt:          now.Add(-2 * 24 * time.Hour),
			JurisdictionCode:    "GBR",
			DataResidencyRegion: "eu-west-2",
			PolicyVersionID:     "policy/reporting/v1.2",
			Payload: map[string]any{
				"export_id":     "e0000000-0000-0000-0000-000000000001",
				"export_type":   "TELECOM_REG_REPORT",
				"report_period": "2026-Q1",
				"storage_ref":   "gs://zoikonex-reports/GBR/2026-Q1/telecom-reg.csv.gz",
				"signed":        true,
			},
		},
		{
			AggregateType:       "RatedCharge",
			AggregateID:         "10000000-0000-0000-0005-000000000001",
			ProducerService:     "billing-rating",
			EventID:             "e0000005-0000-4000-8000-000000000005",
			OccurredAt:          now.Add(-1 * 24 * time.Hour),
			JurisdictionCode:    "ZAF",
			DataResidencyRegion: "af-south-1",
			PolicyVersionID:     "policy/billing/v1.2",
			Payload: map[string]any{
				"charge_id":   "CHG-2026-001",
				"customer_id": "CUST-0002",
				"plan":        "ENTERPRISE_PRO",
				"units":       250,
				"unit_price":  4800,
				"currency":    "ZAR",
			},
		},
	}

	type evidenceResp struct {
		EvidenceID    string    `json:"evidence_id"`
		ChainSequence int64     `json:"chain_sequence"`
		PayloadHash   string    `json:"payload_hash"`
		RecordedAt    time.Time `json:"recorded_at"`
	}

	for i, fix := range fixtures {
		body, _ := json.Marshal(fix)
		resp, err := doRequest("POST", baseURL+"/v1/evidence", token, body)
		if err != nil {
			logger.Error("append failed", slog.Int("index", i), slog.String("error", err.Error()))
			os.Exit(1)
		}
		var res evidenceResp
		if err := json.Unmarshal(resp, &res); err != nil {
			logger.Error("parse response failed", slog.Int("index", i), slog.String("body", string(resp)))
			os.Exit(1)
		}
		logger.Info("evidence appended",
			slog.String("evidence_id", res.EvidenceID),
			slog.Int64("chain_seq", res.ChainSequence),
			slog.String("aggregate_type", fix.AggregateType),
			slog.String("payload_hash", res.PayloadHash[:16]+"…"),
		)
	}

	fmt.Println("\nevidence-ledger seed complete")
	fmt.Println("  records: 5 (Invoice, Payment, KYCApproval, RegulatoryExport, RatedCharge)")
	fmt.Println("  chain:   sequences 1–5 linked")
	fmt.Println("  run:     GET /v1/evidence/verify-range?from=1&to=5 to verify integrity")
}

func getDevToken(baseURL string) (string, error) {
	resp, err := http.Get(baseURL + "/v1/dev/token") //nolint:gosec
	if err != nil {
		return "", fmt.Errorf("GET /v1/dev/token: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("unexpected status %d: %s", resp.StatusCode, body)
	}
	var tok struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &tok); err != nil {
		return "", fmt.Errorf("parse token: %w", err)
	}
	return tok.Token, nil
}

func doRequest(method, url, token string, body []byte) ([]byte, error) {
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, respBody)
	}
	return respBody, nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
