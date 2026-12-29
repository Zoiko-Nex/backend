package dto

import "time"

type PartyResponse struct {
	PartyID   string    `json:"party_id"`
	PartyType string    `json:"party_type"`
	PIIToken  string    `json:"pii_token"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type CustomerResponse struct {
	ID              string     `json:"id"`
	PartyID         string     `json:"party_id"`
	MaskedName      string     `json:"masked_name,omitempty"`
	CustomerType    string     `json:"customer_type"`
	Segment         string     `json:"segment,omitempty"`
	RiskLevel       string     `json:"risk_level,omitempty"`
	LifecycleStatus string     `json:"lifecycle_status"`
	KYCStatus       string     `json:"kyc_status,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	DeletedAt       *time.Time `json:"deleted_at,omitempty"`
}

type AccountResponse struct {
	ID            string `json:"id"`
	CustomerID    string `json:"customer_id"`
	AccountNumber string `json:"account_number"`
	AccountType   string `json:"account_type"`
	CurrencyCode  string `json:"currency_code"`
	Status        string `json:"status"`
	// Where the account is taxed and stored. Billing reads these to compute
	// invoices; they are not personal data.
	JurisdictionCode        string    `json:"jurisdiction_code,omitempty"`
	DataResidencyRegion     string    `json:"data_residency_region,omitempty"`
	CreditLimitMinorUnits   int64     `json:"credit_limit_minor_units,omitempty"`
	CreditLimitCurrencyCode string    `json:"credit_limit_currency_code,omitempty"`
	ParentAccountID         string    `json:"parent_account_id,omitempty"`
	CreatedAt               time.Time `json:"created_at"`
	UpdatedAt               time.Time `json:"updated_at"`
}
