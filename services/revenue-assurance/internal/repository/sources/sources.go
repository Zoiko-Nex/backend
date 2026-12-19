// Package sources reads the carrier to billing check's inputs from the
// domains that own them, relaying the caller's own bearer token so every read
// is made as the caller, for the caller's tenant.
package sources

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
	"time"

	"github.com/zoiko/zoikonex/packages/platform/contextkeys"

	"zoikonex/revenue-assurance/internal/usecase/carrierbilling"
)

type client struct {
	base string
	http *http.Client
}

func newClient(base string, h *http.Client) client {
	if h == nil {
		h = &http.Client{Timeout: 60 * time.Second}
	}
	return client{base: strings.TrimRight(strings.TrimSpace(base), "/"), http: h}
}

func (c client) do(ctx context.Context, method, path string, body, out any) error {
	token, ok := contextkeys.BearerToken(ctx)
	if !ok || token == "" {
		return errors.New("no caller token to relay")
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Code string `json:"code"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&e)
		return fmt.Errorf("HTTP %d %s", resp.StatusCode, e.Code)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out)
}

// Ordering lists the billed lines (order-management-provisioning).
type Ordering struct{ c client }

// NewOrdering builds the order-management client.
func NewOrdering(baseURL string, h *http.Client) *Ordering {
	return &Ordering{c: newClient(baseURL, h)}
}

var _ carrierbilling.Lines = (*Ordering)(nil)

func (o *Ordering) ActiveLines(ctx context.Context, cursor string) ([]carrierbilling.BilledLine, string, error) {
	q := url.Values{"page_size": {"500"}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	var out struct {
		Data       []carrierbilling.BilledLine `json:"data"`
		NextCursor string                      `json:"next_cursor"`
	}
	if err := o.c.do(ctx, http.MethodGet, "/v1/order-activations/active?"+q.Encode(), nil, &out); err != nil {
		return nil, "", err
	}
	return out.Data, out.NextCursor, nil
}

// Integration reads a line at the carrier through the canonical subscriber
// lookup (integration-ecosystem).
type Integration struct{ c client }

// NewIntegration builds the integration-ecosystem client.
func NewIntegration(baseURL string, h *http.Client) *Integration {
	return &Integration{c: newClient(baseURL, h)}
}

var _ carrierbilling.Carrier = (*Integration)(nil)

func (i *Integration) Lookup(ctx context.Context, msisdn, iccid string) (*carrierbilling.CarrierLine, error) {
	sub := map[string]string{}
	if msisdn != "" {
		sub["msisdn"] = msisdn
	}
	if iccid != "" {
		sub["iccid"] = iccid
	}
	var out struct {
		Response struct {
			State         string `json:"state"`
			PlanReference string `json:"plan_reference"`
		} `json:"response"`
	}
	if err := i.c.do(ctx, http.MethodPost, "/v1/providers/provisioning/subscribers/lookup", map[string]any{"subscriber": sub}, &out); err != nil {
		return nil, err
	}
	state := strings.ToUpper(strings.TrimSpace(out.Response.State))
	if state == "" {
		state = "UNKNOWN"
	}
	return &carrierbilling.CarrierLine{State: state, PlanReference: strings.TrimSpace(out.Response.PlanReference)}, nil
}
