// Package customeraccount asks customer-account to decide port-out
// validations (D08, backend #196). The MVNO-C host asks ZoikoNex to validate a
// port-out synchronously; the answer belongs to the domain that holds customer
// accounts, so this client only carries the question and the code back.
//
// It authenticates as integration-ecosystem's platform service account
// (client credentials at identity-tenancy) and names the tenant in
// X-Tenant-ID. Any failure is returned as an error: the callback usecase then
// answers the endpoint's fallback code, which can never release a number.
package customeraccount

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	domcb "zoikonex/integration-ecosystem/internal/domain/callback"
)

// Config is where customer-account and the token endpoint are, and the
// service account's client credentials.
type Config struct {
	BaseURL      string // customer-account, e.g. http://customer-account:8081
	TokenURL     string // identity-tenancy POST /oauth/v1/token
	ClientID     string
	ClientSecret string
}

// Complete reports whether every setting is present.
func (c Config) Complete() bool {
	return strings.TrimSpace(c.BaseURL) != "" && strings.TrimSpace(c.TokenURL) != "" &&
		strings.TrimSpace(c.ClientID) != "" && c.ClientSecret != ""
}

// PortOutValidator implements domcb.PortOutValidator over HTTP.
type PortOutValidator struct {
	cfg    Config
	client *http.Client
	now    func() time.Time

	mu      sync.Mutex
	token   string
	expires time.Time
}

// New builds the validator. The client's timeout bounds the whole synchronous
// answer, so it is kept short.
func New(cfg Config, client *http.Client) *PortOutValidator {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	return &PortOutValidator{cfg: cfg, client: client, now: time.Now}
}

var _ domcb.PortOutValidator = (*PortOutValidator)(nil)

var errTokenRejected = errors.New("customer-account refused the service token")

// ValidatePortOut asks customer-account for the code to answer.
func (v *PortOutValidator) ValidatePortOut(ctx context.Context, req domcb.PortOutRequest) (string, error) {
	code, err := v.ask(ctx, req)
	if errors.Is(err, errTokenRejected) {
		// A token revoked or rotated early: get a new one once.
		v.forgetToken()
		code, err = v.ask(ctx, req)
	}
	return code, err
}

func (v *PortOutValidator) ask(ctx context.Context, req domcb.PortOutRequest) (string, error) {
	token, err := v.serviceToken(ctx)
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(map[string]string{
		"connector_id": req.ConnectorID, "msisdn": req.MSISDN, "account_number": req.AccountNumber,
		"pin": req.Password, "zip": req.ZIP, "name": req.Name,
	})
	if err != nil {
		return "", err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, v.cfg.BaseURL+"/v1/port-out-validations", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("port-out validation: build request: %w", err)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("X-Tenant-ID", req.TenantID)
	resp, err := v.client.Do(r)
	if err != nil {
		return "", fmt.Errorf("port-out validation: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()
	if resp.StatusCode == http.StatusUnauthorized {
		return "", errTokenRejected
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("port-out validation: customer-account answered HTTP %d", resp.StatusCode)
	}
	var out struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil {
		return "", fmt.Errorf("port-out validation: decode: %w", err)
	}
	if out.Code == "" {
		return "", errors.New("port-out validation: customer-account returned no code")
	}
	return out.Code, nil
}

// serviceToken returns a cached client-credentials token, renewed a minute
// before it expires.
func (v *PortOutValidator) serviceToken(ctx context.Context) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.token != "" && v.now().Before(v.expires) {
		return v.token, nil
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {v.cfg.ClientID}, "client_secret": {v.cfg.ClientSecret}}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, v.cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("port-out validation token: build request: %w", err)
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := v.client.Do(r)
	if err != nil {
		return "", fmt.Errorf("port-out validation token: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("port-out validation token: identity answered HTTP %d", resp.StatusCode)
	}
	var t struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&t); err != nil || t.AccessToken == "" {
		return "", errors.New("port-out validation token: no access token in the answer")
	}
	life := time.Duration(t.ExpiresIn)*time.Second - time.Minute
	if life < 0 {
		life = 0
	}
	v.token, v.expires = t.AccessToken, v.now().Add(life)
	return v.token, nil
}

func (v *PortOutValidator) forgetToken() {
	v.mu.Lock()
	v.token = ""
	v.mu.Unlock()
}
