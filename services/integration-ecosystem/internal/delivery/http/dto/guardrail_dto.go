package dto

import "time"

// Guardrail registry responses (ZN-INT-IDD-001 §3, §9, §15). Explicit DTOs so a
// field added to the domain cannot reach the public wire by accident
// (ZN-ADR-018): no tenant, no scoping brand, no identifier HMAC.

type TestSubscriberResponse struct {
	TestSubscriberID string     `json:"test_subscriber_id"`
	IdentifierType   string     `json:"identifier_type"`
	IdentifierLast4  string     `json:"identifier_last4"`
	Label            string     `json:"label"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	CreatedBy        string     `json:"created_by"`
}

type RatePolicyResponse struct {
	RatePolicyID       string    `json:"rate_policy_id"`
	PolicyName         string    `json:"policy_name"`
	Scope              string    `json:"scope"`
	AppliesTo          []string  `json:"applies_to"`
	MaxRequests        int       `json:"max_requests"`
	WindowSeconds      int       `json:"window_seconds"`
	MinIntervalSeconds int       `json:"min_interval_seconds"`
	SourceReference    string    `json:"source_reference"`
	Version            int       `json:"version"`
	UpdatedAt          time.Time `json:"updated_at"`
	UpdatedBy          string    `json:"updated_by"`
}

// BrandAuthorizationResponse names the authorised sub-brand as
// authorized_brand: it is the subject of the authorization, not a scoping
// brand_id, which ZN-ADR-018 keeps off the wire.
type BrandAuthorizationResponse struct {
	BrandAuthorizationID   string    `json:"brand_authorization_id"`
	AuthorizedBrand        string    `json:"authorized_brand"`
	AuthorizationReference string    `json:"authorization_reference"`
	AuthorizedOn           string    `json:"authorized_on"`
	ExpiresOn              string    `json:"expires_on,omitempty"`
	CreatedAt              time.Time `json:"created_at"`
	CreatedBy              string    `json:"created_by"`
}
