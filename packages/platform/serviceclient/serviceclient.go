// Package serviceclient calls another ZoikoNex service as a platform service
// account: client credentials at identity-tenancy, the token cached and renewed,
// and the tenant the call is for named in X-Tenant-ID.
package serviceclient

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
)

// Config is where the service and the token endpoint are, and the service
// account's client credentials.
type Config struct {
	BaseURL      string // e.g. http://customer-account:8081
	TokenURL     string // identity-tenancy POST /oauth/v1/token
	ClientID     string
	ClientSecret string
}

// Complete reports whether every setting is present.
func (c Config) Complete() bool {
	return strings.TrimSpace(c.BaseURL) != "" && strings.TrimSpace(c.TokenURL) != "" &&
		strings.TrimSpace(c.ClientID) != "" && c.ClientSecret != ""
}

// StatusError is an answer other than 2xx. Code is the error envelope's code,
// empty when the answer had none (for example a route that does not exist).
type StatusError struct {
	Status int
	Code   string
}

func (e *StatusError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("the service answered HTTP %d", e.Status)
	}
	return fmt.Sprintf("the service answered HTTP %d %s", e.Status, e.Code)
}

// File is an answer that is not JSON. Pass one as out to Do; a larger answer
// than Max is an error, never a cut file.
type File struct {
	Max  int64
	Body []byte
}

type Client struct {
	cfg    Config
	client *http.Client
	now    func() time.Time

	mu      sync.Mutex
	token   string
	expires time.Time
}

// New builds the client. client may be nil: a 5 second timeout then bounds each
// request.
func New(cfg Config, client *http.Client) *Client {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	return &Client{cfg: cfg, client: client, now: time.Now}
}

// Do sends one call and decodes a 2xx answer into out. body and out may be nil.
// A rejected token (revoked or rotated early) is renewed once.
func (c *Client) Do(ctx context.Context, method, tenantID, path string, body, out any) error {
	err := c.once(ctx, method, tenantID, path, body, out)
	var se *StatusError
	if errors.As(err, &se) && se.Status == http.StatusUnauthorized {
		c.mu.Lock()
		c.token = ""
		c.mu.Unlock()
		err = c.once(ctx, method, tenantID, path, body, out)
	}
	return err
}

func (c *Client) once(ctx context.Context, method, tenantID, path string, body, out any) error {
	token, err := c.serviceToken(ctx)
	if err != nil {
		return err
	}
	var in io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		in = bytes.NewReader(b)
	}
	r, err := http.NewRequestWithContext(ctx, method, c.cfg.BaseURL+path, in)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("X-Tenant-ID", tenantID)
	resp, err := c.client.Do(r)
	if err != nil {
		return err
	}
	defer drain(resp)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Code string `json:"code"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&e)
		return &StatusError{Status: resp.StatusCode, Code: e.Code}
	}
	if out == nil {
		return nil
	}
	if f, ok := out.(*File); ok {
		if f.Body, err = io.ReadAll(io.LimitReader(resp.Body, f.Max+1)); err == nil && int64(len(f.Body)) > f.Max {
			err = fmt.Errorf("the file is larger than %d bytes", f.Max)
		}
		return err
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(out); err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	return nil
}

// serviceToken returns a cached client-credentials token, renewed a minute
// before it expires.
func (c *Client) serviceToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && c.now().Before(c.expires) {
		return c.token, nil
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {c.cfg.ClientID}, "client_secret": {c.cfg.ClientSecret}}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("service token: build request: %w", err)
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.client.Do(r)
	if err != nil {
		return "", fmt.Errorf("service token: %w", err)
	}
	defer drain(resp)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("service token: identity answered HTTP %d", resp.StatusCode)
	}
	var t struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&t); err != nil || t.AccessToken == "" {
		return "", errors.New("service token: no access token in the answer")
	}
	life := time.Duration(t.ExpiresIn)*time.Second - time.Minute
	if life < 0 {
		life = 0
	}
	c.token, c.expires = t.AccessToken, c.now().Add(life)
	return c.token, nil
}

func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
}
