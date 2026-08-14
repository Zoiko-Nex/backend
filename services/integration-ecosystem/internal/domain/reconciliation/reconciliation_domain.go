package reconciliation

import (
	"time"
)

type ReconciliationStatus string

const (
	StatusRunning          ReconciliationStatus = "RUNNING"
	StatusMatched          ReconciliationStatus = "MATCHED"
	StatusDiscrepancyFound ReconciliationStatus = "DISCREPANCY_FOUND"
	StatusFailed           ReconciliationStatus = "FAILED"
)

type ReconciliationProfile struct {
	ProfileID          string    `json:"profile_id"`
	TenantID           string    `json:"tenant_id"`
	DomainName         string    `json:"domain_name"`
	PartnerName        string    `json:"partner_name"`
	ReconciliationType string    `json:"reconciliation_type"` // TWO_WAY, THREE_WAY
	ToleranceAmount    float64   `json:"tolerance_amount"`
	Currency           string    `json:"currency"`
	IsActive           bool      `json:"is_active"`
	CreatedAt          time.Time `json:"created_at"`
}

type ReconciliationRun struct {
	RunID              string               `json:"run_id"`
	ProfileID          string               `json:"profile_id"`
	TenantID           string               `json:"tenant_id"`
	PeriodStart        time.Time            `json:"period_start"`
	PeriodEnd          time.Time            `json:"period_end"`
	Status             ReconciliationStatus `json:"status"`
	TotalRecords       int                  `json:"total_records"`
	MatchedRecords     int                  `json:"matched_records"`
	DiscrepancyRecords int                  `json:"discrepancy_records"`
	TotalVariance      float64              `json:"total_variance"`
	Currency           string               `json:"currency"`
	ExecutedAt         time.Time            `json:"executed_at"`
	CompletedAt        *time.Time           `json:"completed_at,omitempty"`
}

type RecordCompare struct {
	ReferenceID    string  `json:"reference_id"`
	ZoikoAmount    float64 `json:"zoiko_amount"`
	ProviderAmount float64 `json:"provider_amount"`
	LedgerAmount   float64 `json:"ledger_amount"`
}

// EvaluateRun processes a batch of records and computes 3-way reconciliation state.
func EvaluateRun(run *ReconciliationRun, profile *ReconciliationProfile, records []RecordCompare) {
	var totalVariance float64
	var matchedCount int
	var discrepancyCount int

	for _, rec := range records {
		// 3-way compare: Zoiko vs Provider vs Ledger
		diffZoikoProvider := rec.ZoikoAmount - rec.ProviderAmount
		if diffZoikoProvider < 0 {
			diffZoikoProvider = -diffZoikoProvider
		}

		diffZoikoLedger := rec.ZoikoAmount - rec.LedgerAmount
		if diffZoikoLedger < 0 {
			diffZoikoLedger = -diffZoikoLedger
		}

		if diffZoikoProvider <= profile.ToleranceAmount && diffZoikoLedger <= profile.ToleranceAmount {
			matchedCount++
		} else {
			discrepancyCount++
			totalVariance += diffZoikoProvider + diffZoikoLedger
		}
	}

	run.TotalRecords = len(records)
	run.MatchedRecords = matchedCount
	run.DiscrepancyRecords = discrepancyCount
	run.TotalVariance = totalVariance

	if discrepancyCount == 0 {
		run.Status = StatusMatched
	} else {
		run.Status = StatusDiscrepancyFound
	}
	now := time.Now()
	run.CompletedAt = &now
}
