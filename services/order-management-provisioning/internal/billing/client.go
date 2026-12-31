// Package billing reads billing-invoice's monthly plans with the caller's own
// token, so that lines are never taken back out once their billing began.
package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"zoikonex/order-management-provisioning/internal/customeraccount"
)

// ErrUnavailable: billing could not be asked, or the caller may not see it.
var ErrUnavailable = errors.New("it could not be checked whether billing has begun; you need access to billing for this")

type Client struct {
	baseURL string
	http    *http.Client
}

func New(baseURL string) *Client {
	return &Client{baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"), http: &http.Client{Timeout: 3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

const page = 100

// PlanLines returns the line references of every plan the account ever had.
func (c *Client) PlanLines(ctx context.Context, accountID string) ([]string, error) {
	out := []string{}
	for offset := 0; ; offset += page {
		var got struct {
			Data []struct {
				LineReference string `json:"line_reference"`
			} `json:"data"`
		}
		q := url.Values{"account_id": {accountID}, "limit": {fmt.Sprint(page)}, "offset": {fmt.Sprint(offset)}}
		if err := c.get(ctx, "/v1/subscriptions?"+q.Encode(), &got); err != nil {
			return nil, err
		}
		for _, s := range got.Data {
			out = append(out, s.LineReference)
		}
		if len(got.Data) < page {
			return out, nil
		}
	}
}

func (c *Client) get(ctx context.Context, path string, dst any) error {
	token := customeraccount.BearerToken(ctx)
	if token == "" || c.baseURL == "" {
		return ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w (%d)", ErrUnavailable, resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(dst); err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return nil
}
