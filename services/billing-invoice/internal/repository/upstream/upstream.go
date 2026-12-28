// Package upstream reads another service with the caller's own token, so that
// service applies the caller's tenant and permissions.
package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
)

// NewClient builds the HTTP client these reads use. It follows no redirect, so
// the caller's token is never sent anywhere else.
func NewClient() *http.Client {
	return &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// Get decodes a 200 answer into out and returns the status. The error is set
// when there was no usable answer at all.
func Get(ctx context.Context, client *http.Client, url string, out any) (int, error) {
	token, ok := contextkeys.BearerToken(ctx)
	if !ok || token == "" {
		return 0, errors.New("no caller token to present")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, errors.New("build request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if corr, ok := contextkeys.CorrelationID(ctx); ok && corr != "" {
		req.Header.Set("X-Correlation-Id", corr)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, errors.New("request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out); err != nil {
		return resp.StatusCode, errors.New("invalid response")
	}
	return resp.StatusCode, nil
}
