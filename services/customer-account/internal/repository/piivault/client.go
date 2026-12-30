// Package piivault is customer-account's client of identity-tenancy's personal
// data vault (ZN-ADR-013).
package piivault

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
)

var (
	ErrErased      = errors.New("the details were erased from the vault")
	ErrUnavailable = errors.New("the personal data vault cannot be used")
)

// Purposes customer-account reads for, each a scope of its service account.
const (
	PurposeSecurityAlert  = "security_alert"
	PurposeServiceMessage = "service_message"
	PurposeCustomerCare   = "customer_care"
)

type Client struct{ svc *serviceclient.Client }

func New(cfg serviceclient.Config, client *http.Client) *Client {
	return &Client{svc: serviceclient.New(cfg, client)}
}

// Store keeps the fields under the subject and returns their token.
func (c *Client) Store(ctx context.Context, tenantID, brandID, subjectID string, fields map[string]string) (string, error) {
	var out struct {
		Token string `json:"pii_token"`
	}
	err := c.svc.Do(ctx, http.MethodPost, tenantID, "/v1/pii/store",
		map[string]any{"brand_id": brandID, "subject_id": subjectID, "fields": fields}, &out)
	if err != nil {
		return "", wrap("store", err)
	}
	if out.Token == "" {
		return "", fmt.Errorf("%w: store: no token in the answer", ErrUnavailable)
	}
	return out.Token, nil
}

// Search returns the tokens of the tenant's records with this name, email or
// phone number, earlier ones included. field is name, email or phone.
func (c *Client) Search(ctx context.Context, tenantID, field, value, requestedBy string) ([]string, error) {
	var out struct {
		Tokens []string `json:"pii_tokens"`
	}
	err := c.svc.Do(ctx, http.MethodPost, tenantID, "/v1/pii/search",
		map[string]string{"field": field, "value": value, "requested_by": requestedBy}, &out)
	return out.Tokens, wrap("search", err)
}

// Read returns the fields the purpose may see.
func (c *Client) Read(ctx context.Context, tenantID, token, purpose string) (map[string]string, error) {
	var out struct {
		Fields map[string]string `json:"fields"`
	}
	err := c.svc.Do(ctx, http.MethodGet, tenantID, "/v1/pii/"+url.PathEscape(token)+"?purpose="+url.QueryEscape(purpose), nil, &out)
	return out.Fields, wrap("read", err)
}

// Erase destroys everything held for the token's subject. A token the vault
// does not know holds nothing, so there is nothing to erase.
func (c *Client) Erase(ctx context.Context, tenantID, token, evidenceID string) error {
	q := url.Values{"reason": {"ERASURE_REQUEST"}, "evidence_id": {evidenceID}}
	err := c.svc.Do(ctx, http.MethodDelete, tenantID, "/v1/pii/"+url.PathEscape(token)+"?"+q.Encode(), nil, nil)
	var se *serviceclient.StatusError
	if errors.As(err, &se) && se.Status == http.StatusNotFound && se.Code == "NOT_FOUND" {
		return nil
	}
	return wrap("erase", err)
}

func wrap(what string, err error) error {
	if err == nil {
		return nil
	}
	var se *serviceclient.StatusError
	if errors.As(err, &se) && se.Status == http.StatusGone {
		return ErrErased
	}
	return fmt.Errorf("%w: %s: %v", ErrUnavailable, what, err)
}
