package dto

import "time"

// OrderResponse is the public, hardened representation of an Order.
// Physically redlines WorkflowID, CausationID, and internal platform telemetry.
type OrderResponse struct {
	ID               string     `json:"id"`
	Status           string     `json:"status"`
	OrderType        string     `json:"order_type"`
	CustomerID       string     `json:"customer_id"`
	AccountID        string     `json:"account_id"`
	SubscriberID     string     `json:"subscriber_id,omitempty"`
	CatalogVersionID string     `json:"catalog_version_id,omitempty"`
	PolicyVersionID  string     `json:"policy_version_id,omitempty"`
	JurisdictionCode string     `json:"jurisdiction_code,omitempty"`
	CountryCode      string     `json:"country_code,omitempty"`
	CurrencyCode     string     `json:"currency_code,omitempty"`
	FailureReason    string     `json:"failure_reason,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at,omitempty"`
	Version          int        `json:"version,omitempty"`
}

// OrderItemResponse redlines internal tracking IDs.
type OrderItemResponse struct {
	ID               string    `json:"id"`
	OrderID          string    `json:"order_id"`
	ProductID        string    `json:"product_id"`
	OfferID          string    `json:"offer_id,omitempty"`
	Quantity         int       `json:"quantity"`
	AmountMinorUnits int64     `json:"amount_minor_units"`
	CurrencyCode     string    `json:"currency_code"`
	CreatedAt        time.Time `json:"created_at"`
}

// ProvisioningResponse redlines service provider credentials and internal saga trace IDs.
type ProvisioningResponse struct {
	ID               string     `json:"id"`
	OrderID          string     `json:"order_id"`
	Status           string     `json:"status"`
	NetworkIdentity  string     `json:"network_identity,omitempty"`
	ServiceType      string     `json:"service_type,omitempty"`
	JurisdictionCode string     `json:"jurisdiction_code,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at,omitempty"`
}

// SIMResponse redlines internal tracking IDs and platform metadata.
type SIMResponse struct {
	ID               string    `json:"id"`
	ICCID            string    `json:"iccid"`
	EID              string    `json:"eid,omitempty"`
	IMSI             string    `json:"imsi,omitempty"`
	MSISDN           string    `json:"msisdn,omitempty"`
	SIMType          string    `json:"sim_type"`
	Status           string    `json:"status"`
	JurisdictionCode string    `json:"jurisdiction_code,omitempty"`
	CustomerID       string    `json:"customer_id,omitempty"`
	AccountID        string    `json:"account_id,omitempty"`
	SubscriberID     string    `json:"subscriber_id,omitempty"`
	OrderID          string    `json:"order_id,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at,omitempty"`
}
