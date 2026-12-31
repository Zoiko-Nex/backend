// Package catalogueclient reads a product's verified carrier and billing codes
// from Product Catalogue (issue #230) with Order Management's own machine
// identity, one per brand.
//
// The credential is separate from the provider-gateway credential: each brand
// has a service account whose only scope is catalogue:carrier_codes:read. A
// token for any other tenant or brand, of any other identity type, or carrying
// any role besides that one is refused before it is used, so a misconfigured
// credential (for example the gateway's) can never read codes, and this one can
// never be used for anything else. Callers' own tokens are never used here.
package catalogueclient

import (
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

// Scope is the one grant a catalogue credential carries.
const Scope = "catalogue:carrier_codes:read"

// Credential is one brand's catalogue machine identity.
type Credential struct {
	TenantID     string `json:"tenant_id"`
	BrandID      string `json:"brand_id"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}

// LoadCredentials reads the catalogue credentials file (a read-only mounted
// secret).
func LoadCredentials(path string) ([]Credential, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read catalogue credentials: %w", err)
	}
	var creds []Credential
	if err := json.Unmarshal(b, &creds); err != nil {
		return nil, fmt.Errorf("parse catalogue credentials: %w", err)
	}
	seen := map[string]bool{}
	for i, c := range creds {
		if c.TenantID == "" || c.BrandID == "" || c.ClientID == "" || c.ClientSecret == "" {
			return nil, fmt.Errorf("catalogue credential %d: tenant_id, brand_id, client_id and client_secret are required", i)
		}
		k := key(c.TenantID, c.BrandID)
		if seen[k] {
			return nil, fmt.Errorf("catalogue credential %d: a second credential for the same brand", i)
		}
		seen[k] = true
	}
	return creds, nil
}

// Client implements activation.CarrierCodeSource over HTTP.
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

// New builds a client. A nil http client gets a ten-second default.
func New(baseURL, tokenURL string, creds []Credential, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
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

// Configured reports whether the brand has a catalogue credential.
func (c *Client) Configured(tenantID, brandID string) bool {
	if c == nil || c.baseURL == "" || c.tokenURL == "" {
		return false
	}
	_, ok := c.creds[key(tenantID, brandID)]
	return ok
}

func unavailable(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{domain.ErrCarrierVerificationUnavailable}, args...)...)
}

// VerifiedCarrierCodes reads GET /v1/products/{id}/verified-carrier-codes.
// 404 and 422 mean the product has no verified codes for this brand; anything
// else unexpected is "unavailable". Both refuse the activation.
func (c *Client) VerifiedCarrierCodes(ctx context.Context, tenantID, brandID, productID string) (*activationUC.VerifiedCarrierCodes, error) {
	if !c.Configured(tenantID, brandID) {
		return nil, unavailable("no catalogue credential for this brand")
	}
	token, err := c.token(ctx, tenantID, brandID)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		c.baseURL+"/v1/products/"+url.PathEscape(productID)+"/verified-carrier-codes", nil)
	if err != nil {
		return nil, unavailable("%v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, unavailable("catalogue request failed")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusUnprocessableEntity:
		return nil, domain.ErrCarrierCodesNotVerified
	case http.StatusUnauthorized:
		c.forget(tenantID, brandID)
		return nil, unavailable("catalogue refused the credential (401)")
	default:
		return nil, unavailable("catalogue answered %d", resp.StatusCode)
	}
	var out struct {
		ProductID           string `json:"product_id"`
		BrandID             string `json:"brand_id"`
		Status              string `json:"status"`
		CarrierMappingState string `json:"carrier_mapping_state"`
		CarrierCode         string `json:"carrier_code"`
		BillingCode         string `json:"billing_code"`
		MappingVerifiedAt   string `json:"mapping_verified_at"`
		MappingFingerprint  string `json:"mapping_fingerprint"`
		FingerprintVersion  int    `json:"fingerprint_version"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, unavailable("unreadable catalogue answer")
	}
	if out.FingerprintVersion != 1 {
		return nil, unavailable("unsupported mapping fingerprint version %d", out.FingerprintVersion)
	}
	verifiedAt, err := time.Parse(time.RFC3339Nano, out.MappingVerifiedAt)
	if err != nil {
		return nil, unavailable("unreadable mapping_verified_at")
	}
	return &activationUC.VerifiedCarrierCodes{
		ProductID: out.ProductID, BrandID: out.BrandID, Status: out.Status, CarrierMappingState: out.CarrierMappingState,
		CarrierCode: out.CarrierCode, BillingCode: out.BillingCode, MappingFingerprint: out.MappingFingerprint,
		MappingVerifiedAt: verifiedAt.UTC(),
	}, nil
}

func (c *Client) forget(tenantID, brandID string) {
	c.mu.Lock()
	delete(c.tokens, key(tenantID, brandID))
	c.mu.Unlock()
}

// token returns the brand's catalogue access token, fetching a new one
// shortly before the cached one expires.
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
		return "", unavailable("%v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", unavailable("token request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", unavailable("token request refused (%d)", resp.StatusCode)
	}
	var tr struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&tr); err != nil || tr.AccessToken == "" {
		return "", unavailable("unreadable token answer")
	}
	if err := checkToken(tr.AccessToken, cred); err != nil {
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

// ErrCredentialNotLeastPrivilege: the configured credential's token is not a
// machine token of the configured tenant and brand whose only role is Scope.
var ErrCredentialNotLeastPrivilege = errors.New("catalogue credential is not a machine credential of this brand holding only " + Scope)

// checkToken reads the token's own claims. Signature verification is
// Product Catalogue's; this refuses a misconfigured or over-privileged
// credential before it is used.
func checkToken(token string, cred Credential) error {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return fmt.Errorf("%w: %w", domain.ErrCarrierVerificationUnavailable, ErrCredentialNotLeastPrivilege)
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return fmt.Errorf("%w: %w", domain.ErrCarrierVerificationUnavailable, ErrCredentialNotLeastPrivilege)
	}
	var claims struct {
		TenantID     string   `json:"tenant_id"`
		BrandID      string   `json:"brand_id"`
		IdentityType string   `json:"identity_type"`
		Roles        []string `json:"roles"`
	}
	if json.Unmarshal(payload, &claims) != nil ||
		!strings.EqualFold(strings.TrimPrefix(claims.TenantID, "ten_"), cred.TenantID) ||
		!strings.EqualFold(claims.BrandID, cred.BrandID) ||
		!strings.EqualFold(claims.IdentityType, "Machine") ||
		len(claims.Roles) != 1 || claims.Roles[0] != Scope {
		return fmt.Errorf("%w: %w", domain.ErrCarrierVerificationUnavailable, ErrCredentialNotLeastPrivilege)
	}
	return nil
}
