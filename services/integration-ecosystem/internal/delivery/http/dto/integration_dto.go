package dto

import "time"

type ConnectorResponse struct {
	ConnectorID   string    `json:"connector_id"`
	ConnectorName string    `json:"connector_name"`
	ConnectorType string    `json:"connector_type"`
	ProviderName  string    `json:"provider_name"`
	Status        string    `json:"status"`
	BaseURL       string    `json:"base_url,omitempty"`
	AuthType      string    `json:"auth_type"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type DLQRecordResponse struct {
	DLQID         string    `json:"dlq_id"`
	ConnectorID   string    `json:"connector_id"`
	EventType     string    `json:"event_type"`
	PayloadJSON   string    `json:"payload_json"`
	FailureReason string    `json:"failure_reason"`
	RetryCount    int       `json:"retry_count"`
	Status        string    `json:"status"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}
