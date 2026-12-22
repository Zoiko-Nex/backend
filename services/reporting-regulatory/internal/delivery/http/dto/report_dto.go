package dto

import "time"

type ExportResponse struct {
	ExportID         string     `json:"export_id"`
	JurisdictionCode string     `json:"jurisdiction_code"`
	ExportType       string     `json:"export_type"`
	ReportPeriod     string     `json:"report_period"`
	Status           string     `json:"status"`
	SubmittedAt      *time.Time `json:"submitted_at,omitempty"`
	SubmittedBy      string     `json:"submitted_by,omitempty"`
	FilingReference  string     `json:"filing_reference,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}
