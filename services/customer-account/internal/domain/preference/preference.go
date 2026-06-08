package preference

import (
	"errors"
	"time"
)

type CustomerPreference struct {
	PreferenceID    string
	CustomerID      string
	PreferenceKey   string
	PreferenceValue string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type PreferenceEvent struct {
	CustomerID    string    `json:"customer_id"`
	TenantID      string    `json:"tenant_id"`
	PreferenceKey string    `json:"preference_key"`
	EventType     string    `json:"event_type"`
	Timestamp     time.Time `json:"timestamp"`
}

func (p *CustomerPreference) Validate() error {
	if p.CustomerID == "" {
		return errors.New("customer ID is required")
	}
	if p.PreferenceKey == "" {
		return errors.New("preference key is required")
	}
	return nil
}

func (p *CustomerPreference) Upsert(id, customerID, key, value string) (*PreferenceEvent, error) {
	p.PreferenceID = id
	p.CustomerID = customerID
	p.PreferenceKey = key
	p.PreferenceValue = value
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now

	if err := p.Validate(); err != nil {
		return nil, err
	}

	return &PreferenceEvent{CustomerID: p.CustomerID, PreferenceKey: p.PreferenceKey, EventType: "PreferenceUpdated", Timestamp: p.UpdatedAt}, nil
}
