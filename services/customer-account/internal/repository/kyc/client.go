// Package kyc reads a customer's KYC case from custmr-lfc-kyc so activation can
// be gated on a real approval rather than assumed.
package kyc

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

	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
)

// Case is the part of the KYC service's case response activation depends on.
type Case struct {
	CaseID    string     `json:"case_id"`
	Status    string     `json:"status"`
	ExpiresAt *time.Time `json:"expires_at"`
}

// ErrNoCase means the KYC service has no case for the customer.
var ErrNoCase = errors.New("no KYC case for this customer")

// Client calls GET /v1/kyc/customers/{customer_id}/case on custmr-lfc-kyc.
//
// It relays the caller's own bearer token (as billing does with tax), so the
// KYC service applies its usual tenant and scope checks to the same identity
// that asked for the activation. There is no service account to leak.
type Client struct {
	baseURL string
	http    *http.Client
}

func NewClient(baseURL string) *Client {
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		http:    &http.Client{Timeout: 5 * time.Second},
	}
}

// LatestCase returns the customer's most recent KYC case.
func (c *Client) LatestCase(ctx context.Context, customerID string) (*Case, error) {
	token, ok := contextkeys.BearerToken(ctx)
	if !ok || token == "" {
		return nil, errors.New("KYC check needs the caller's token; none in context")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		c.baseURL+"/v1/kyc/customers/"+url.PathEscape(customerID)+"/case", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if cid, ok := contextkeys.CorrelationID(ctx); ok {
		req.Header.Set("X-Correlation-ID", cid)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("KYC service unreachable: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, ErrNoCase
	default:
		return nil, fmt.Errorf("KYC service answered %d", resp.StatusCode)
	}
	var out Case
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("KYC service response unreadable: %w", err)
	}
	return &out, nil
}
