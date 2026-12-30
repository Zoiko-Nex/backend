// Package transit keeps the vault's subject keys in HashiCorp Vault's transit
// engine: they wrap and unwrap data keys there and never leave it.
package transit

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"zoikonex/identity-tenancy/internal/domain/piivault"
)

const mount = "/v1/transit/"

type Client struct {
	addr, token string
	http        *http.Client
}

var _ piivault.KeyService = (*Client)(nil)

// New builds the client. client may be nil.
func New(addr, token string, client *http.Client) *Client {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &Client{addr: strings.TrimRight(addr, "/"), token: token, http: client}
}

type answer struct {
	Data struct {
		Ciphertext string `json:"ciphertext"`
		Plaintext  string `json:"plaintext"`
		Batch      []struct {
			HMAC string `json:"hmac"`
		} `json:"batch_results"`
	} `json:"data"`
}

// call returns the HTTP status. Vault's error text is not passed on: it can
// repeat what was sent.
func (c *Client) call(ctx context.Context, method, path string, body any) (*answer, int, error) {
	var in io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		in = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.addr+mount+path, in)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("X-Vault-Token", c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %v", piivault.ErrKeyUnavailable, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()
	var a answer
	switch resp.StatusCode {
	case http.StatusOK:
		if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&a); err != nil {
			return nil, resp.StatusCode, fmt.Errorf("%w: unreadable answer", piivault.ErrKeyUnavailable)
		}
	case http.StatusNoContent:
	default:
		return nil, resp.StatusCode, fmt.Errorf("%w: HTTP %d", piivault.ErrKeyUnavailable, resp.StatusCode)
	}
	return &a, resp.StatusCode, nil
}

func (c *Client) CreateKey(ctx context.Context, name string) error {
	_, _, err := c.call(ctx, http.MethodPost, "keys/"+name, map[string]any{"type": "aes256-gcm96"})
	return err
}

func (c *Client) Wrap(ctx context.Context, name string, dek []byte) (string, error) {
	a, _, err := c.call(ctx, http.MethodPost, "encrypt/"+name, map[string]string{"plaintext": base64.StdEncoding.EncodeToString(dek)})
	if err != nil {
		return "", err
	}
	if a.Data.Ciphertext == "" {
		return "", fmt.Errorf("%w: no ciphertext in the answer", piivault.ErrKeyUnavailable)
	}
	return a.Data.Ciphertext, nil
}

func (c *Client) Unwrap(ctx context.Context, name, wrapped string) ([]byte, error) {
	a, _, err := c.call(ctx, http.MethodPost, "decrypt/"+name, map[string]string{"ciphertext": wrapped})
	if err != nil {
		return nil, err
	}
	dek, err := base64.StdEncoding.DecodeString(a.Data.Plaintext)
	if err != nil || len(dek) != 32 {
		return nil, fmt.Errorf("%w: the data key is not usable", piivault.ErrKeyUnavailable)
	}
	return dek, nil
}

func (c *Client) Digests(ctx context.Context, name string, inputs []string) ([]string, error) {
	batch := make([]map[string]string, len(inputs))
	for i, s := range inputs {
		batch[i] = map[string]string{"input": base64.StdEncoding.EncodeToString([]byte(s))}
	}
	a, _, err := c.call(ctx, http.MethodPost, "hmac/"+name+"/sha2-256", map[string]any{"batch_input": batch})
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(inputs))
	for _, r := range a.Data.Batch {
		if r.HMAC != "" {
			out = append(out, r.HMAC)
		}
	}
	if len(out) != len(inputs) {
		return nil, fmt.Errorf("%w: a digest is missing in the answer", piivault.ErrKeyUnavailable)
	}
	return out, nil
}

// DestroyKey deletes the key. Transit refuses that until the key is marked
// deletable, which is done here and nowhere else.
func (c *Client) DestroyKey(ctx context.Context, name string) error {
	if _, status, err := c.call(ctx, http.MethodGet, "keys/"+name, nil); err != nil {
		if status == http.StatusNotFound {
			return nil
		}
		return err
	}
	if _, _, err := c.call(ctx, http.MethodPost, "keys/"+name+"/config", map[string]bool{"deletion_allowed": true}); err != nil {
		return err
	}
	_, _, err := c.call(ctx, http.MethodDelete, "keys/"+name, nil)
	return err
}
