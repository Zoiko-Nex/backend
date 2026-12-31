// Package ieclient calls the Integration Ecosystem's canonical SIM activation,
// its line changes, and their status reads, as the brand's own machine identity.
//
// Each brand has its own identity-tenancy service account (scope
// integration:provider:invoke) in its own tenant. The Integration Ecosystem
// resolves the connector from that token's tenant and brand, so a brand's
// activation can only ever reach that brand's MVNO-C account and stock. A
// token whose tenant or brand differs from the brand it is configured for is
// refused before any call.
package ieclient

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	domain "zoikonex/order-management-provisioning/internal/domain/activation"
	activationUC "zoikonex/order-management-provisioning/internal/usecase/activation"
)

// Credential is one brand's machine identity.
type Credential struct {
	TenantID     string `json:"tenant_id"`
	BrandID      string `json:"brand_id"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}

// LoadCredentials reads the brand credentials file (a mounted secret).
func LoadCredentials(path string) ([]Credential, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read provider gateway credentials: %w", err)
	}
	var creds []Credential
	if err := json.Unmarshal(b, &creds); err != nil {
		return nil, fmt.Errorf("parse provider gateway credentials: %w", err)
	}
	seen := map[string]bool{}
	for i, c := range creds {
		if c.TenantID == "" || c.BrandID == "" || c.ClientID == "" || c.ClientSecret == "" {
			return nil, fmt.Errorf("provider gateway credential %d: tenant_id, brand_id, client_id and client_secret are required", i)
		}
		k := key(c.TenantID, c.BrandID)
		if seen[k] {
			return nil, fmt.Errorf("provider gateway credential %d: a second credential for the same brand", i)
		}
		seen[k] = true
	}
	return creds, nil
}

// Client implements activation.ProviderGateway over HTTP.
type Client struct {
	baseURL  string
	tokenURL string
	http     *http.Client
	creds    map[string]Credential
	now      func() time.Time

	mu     sync.Mutex
	tokens map[string]cachedToken
}

type cachedToken struct {
	value   string
	expires time.Time
}

// New builds a client. A nil http client gets a three-minute default. A
// request cut short is not a failure: the gateway finishes it, and the
// status read reports what happened.
func New(baseURL, tokenURL string, creds []Credential, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 3 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}
	}
	m := make(map[string]Credential, len(creds))
	for _, c := range creds {
		m[key(c.TenantID, c.BrandID)] = c
	}
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"), tokenURL: strings.TrimSpace(tokenURL),
		http: httpClient, creds: m, now: time.Now, tokens: map[string]cachedToken{},
	}
}

func key(tenantID, brandID string) string {
	return strings.ToLower(strings.TrimSpace(tenantID)) + "|" + strings.ToLower(strings.TrimSpace(brandID))
}

func (c *Client) Configured(tenantID, brandID string) bool {
	if c == nil || c.baseURL == "" || c.tokenURL == "" {
		return false
	}
	_, ok := c.creds[key(tenantID, brandID)]
	return ok
}

type subscriberRef struct {
	ICCID string `json:"iccid"`
}

type activateBody struct {
	Subscriber       subscriberRef            `json:"subscriber"`
	PlanReference    string                   `json:"plan_reference"`
	BillingReference string                   `json:"billing_reference"`
	PostalCode       string                   `json:"postal_code"`
	EmergencyAddress *domain.EmergencyAddress `json:"emergency_address,omitempty"`
	IdempotencyKey   string                   `json:"idempotency_key"`
	// Issue #230: the activation's verified snapshot; omitted for a
	// GRANDFATHERED activation.
	ExpectedProviderPlan        string `json:"expected_provider_plan,omitempty"`
	ExpectedProviderBillingCode string `json:"expected_provider_billing_code,omitempty"`
}

func (c *Client) ActivateSIM(ctx context.Context, tenantID, brandID string, req activationUC.ActivationRequest) (*activationUC.ActivationAccepted, error) {
	var out struct {
		Response struct {
			ProviderReference string `json:"provider_reference"`
		} `json:"response"`
		InvocationID string `json:"invocation_id"`
		Replayed     bool   `json:"replayed"`
	}
	body := activateBody{
		Subscriber: subscriberRef{ICCID: req.ICCID}, PlanReference: req.PlanReference,
		BillingReference: req.BillingReference, PostalCode: req.PostalCode,
		EmergencyAddress: req.EmergencyAddress, IdempotencyKey: req.IdempotencyKey,
		ExpectedProviderPlan: req.ExpectedProviderPlan, ExpectedProviderBillingCode: req.ExpectedProviderBillingCode,
	}
	if err := c.post(ctx, tenantID, brandID, "/v1/providers/provisioning/sims/activate", req.IdempotencyKey, req.CorrelationID, body, &out); err != nil {
		return nil, err
	}
	return &activationUC.ActivationAccepted{
		ProviderReference: out.Response.ProviderReference, InvocationID: out.InvocationID, Replayed: out.Replayed,
	}, nil
}

// ValidateActivationMapping asks the gateway, read-only, whether the brand's
// connector resolves the references to the expected provider codes (issue
// #230). No Idempotency-Key: nothing is sent and nothing is claimed.
func (c *Client) ValidateActivationMapping(ctx context.Context, tenantID, brandID string, req activationUC.MappingCheck) (*activationUC.MappingCheckResult, error) {
	var out struct {
		Result           string   `json:"result"`
		MismatchedFields []string `json:"mismatched_fields"`
	}
	body := map[string]string{
		"plan_reference": req.PlanReference, "billing_reference": req.BillingReference,
		"expected_provider_plan": req.ExpectedProviderPlan, "expected_provider_billing_code": req.ExpectedProviderBillingCode,
	}
	if err := c.post(ctx, tenantID, brandID, "/v1/providers/provisioning/sims/activation-mapping/validate", "", "", body, &out); err != nil {
		return nil, err
	}
	return &activationUC.MappingCheckResult{Result: out.Result, MismatchedFields: out.MismatchedFields}, nil
}

func (c *Client) ActivationStatus(ctx context.Context, tenantID, brandID, idemKey, iccid string) (*activationUC.ProviderStatus, error) {
	return c.status(ctx, tenantID, brandID, "/v1/providers/provisioning/sims/activation-status",
		map[string]any{"idempotency_key": idemKey, "subscriber": subscriberRef{ICCID: iccid}})
}

// status reads what became of a write.
func (c *Client) status(ctx context.Context, tenantID, brandID, path string, body any) (*activationUC.ProviderStatus, error) {
	var out struct {
		Status                string `json:"status"`
		ConfirmedBy           string `json:"confirmed_by"`
		MSISDN                string `json:"msisdn"`
		ProviderTransactionID string `json:"provider_transaction_id"`
		ProviderResultCode    string `json:"provider_result_code"`
		InvocationID          string `json:"invocation_id"`
		Detail                string `json:"detail"`
	}
	if err := c.post(ctx, tenantID, brandID, path, "", "", body, &out); err != nil {
		return nil, err
	}
	switch out.Status {
	case domain.ProviderNotSent, domain.ProviderInProgress, domain.ProviderPending, domain.ProviderOutcomeUnknown,
		domain.ProviderRejected, domain.ProviderConfirmed:
	default:
		// An answer this client does not understand is not evidence of anything.
		return nil, fmt.Errorf("%w: unknown status %q", activationUC.ErrGatewayUnavailable, out.Status)
	}
	return &activationUC.ProviderStatus{
		Status: out.Status, ConfirmedBy: out.ConfirmedBy, MSISDN: out.MSISDN,
		ProviderTransactionID: out.ProviderTransactionID, ProviderResultCode: out.ProviderResultCode,
		InvocationID: out.InvocationID, Detail: out.Detail,
	}, nil
}

func (c *Client) post(ctx context.Context, tenantID, brandID, path, idemKey, correlationID string, body, dst any) error {
	if !c.Configured(tenantID, brandID) {
		return activationUC.ErrGatewayUnavailable
	}
	token, err := c.token(ctx, tenantID, brandID)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}
	if correlationID != "" {
		req.Header.Set("X-Correlation-Id", correlationID)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", activationUC.ErrGatewayUnavailable, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if err := json.Unmarshal(raw, dst); err != nil {
			return fmt.Errorf("%w: unreadable answer: %v", activationUC.ErrGatewayUnavailable, err)
		}
		return nil
	}
	var envelope struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		Retryable bool   `json:"retryable"`
		Details   struct {
			Reason string `json:"reason"`
		} `json:"details"`
	}
	_ = json.Unmarshal(raw, &envelope)
	if resp.StatusCode == http.StatusUnauthorized {
		c.forget(tenantID, brandID)
	}
	return &activationUC.GatewayError{HTTPStatus: resp.StatusCode, Code: envelope.Code, Message: envelope.Message,
		Retryable: envelope.Retryable, Reason: envelope.Details.Reason}
}

func (c *Client) forget(tenantID, brandID string) {
	c.mu.Lock()
	delete(c.tokens, key(tenantID, brandID))
	c.mu.Unlock()
}

// token returns the brand's access token, fetching a new one shortly before
// the cached one expires.
func (c *Client) token(ctx context.Context, tenantID, brandID string) (string, error) {
	k := key(tenantID, brandID)
	c.mu.Lock()
	if t, ok := c.tokens[k]; ok && c.now().Before(t.expires) {
		c.mu.Unlock()
		return t.value, nil
	}
	c.mu.Unlock()

	cred := c.creds[k]
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {cred.ClientID}, "client_secret": {cred.ClientSecret}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: token request failed", activationUC.ErrGatewayUnavailable)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: token request refused (%d)", activationUC.ErrGatewayUnavailable, resp.StatusCode)
	}
	var tr struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&tr); err != nil || tr.AccessToken == "" {
		return "", fmt.Errorf("%w: unreadable token answer", activationUC.ErrGatewayUnavailable)
	}
	if err := matchesBrand(tr.AccessToken, cred); err != nil {
		return "", err
	}
	ttl := time.Duration(tr.ExpiresIn) * time.Second
	if ttl <= 0 || ttl > 15*time.Minute {
		ttl = 15 * time.Minute
	}
	c.mu.Lock()
	c.tokens[k] = cachedToken{value: tr.AccessToken, expires: c.now().Add(ttl - time.Minute)}
	c.mu.Unlock()
	return tr.AccessToken, nil
}

// ErrCredentialMismatch: a configured credential's token belongs to another
// tenant or brand. Using it would act on another brand's account and stock.
var ErrCredentialMismatch = errors.New("provider gateway credential does not belong to the brand it is configured for")

// matchesBrand checks the token's own tenant and brand claims. Signature
// verification is the Integration Ecosystem's; this only refuses a
// misconfigured credential before it is used.
func matchesBrand(token string, cred Credential) error {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ErrCredentialMismatch
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ErrCredentialMismatch
	}
	var claims struct {
		TenantID string `json:"tenant_id"`
		BrandID  string `json:"brand_id"`
	}
	if json.Unmarshal(payload, &claims) != nil ||
		!strings.EqualFold(strings.TrimPrefix(claims.TenantID, "ten_"), cred.TenantID) ||
		!strings.EqualFold(claims.BrandID, cred.BrandID) {
		return ErrCredentialMismatch
	}
	return nil
}
