// Package integration reads a line's usage through integration-ecosystem's
// canonical provider gateway (provisioning.subscriber.usage). It relays the
// caller's own bearer token, so the read is made as the caller, for the
// caller's tenant, with the caller's permissions.
package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/contextkeys"

	"zoikonex/usage-ingestion-mediation/internal/domain/carrierusage"
)

// UsageGateway implements carrierusage.Gateway over HTTP.
type UsageGateway struct {
	baseURL string
	client  *http.Client
}

var _ carrierusage.Gateway = (*UsageGateway)(nil)

// NewUsageGateway builds the gateway client.
func NewUsageGateway(baseURL string, client *http.Client) *UsageGateway {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &UsageGateway{baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"), client: client}
}

// ErrGateway wraps every failure to read usage from the carrier.
var ErrGateway = errors.New("the carrier usage could not be read")

func (g *UsageGateway) ReadUsage(ctx context.Context, msisdn, iccid string) (*carrierusage.Reading, error) {
	token, ok := contextkeys.BearerToken(ctx)
	if !ok || token == "" {
		return nil, fmt.Errorf("%w: no caller token to relay", ErrGateway)
	}
	body, _ := json.Marshal(map[string]any{"subscriber": map[string]string{"msisdn": msisdn, "iccid": iccid}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.baseURL+"/v1/providers/provisioning/subscribers/usage", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrGateway, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&e)
		return nil, fmt.Errorf("%w: integration answered HTTP %d %s %s", ErrGateway, resp.StatusCode, e.Code, e.Message)
	}
	var out struct {
		Response struct {
			Buckets []carrierusage.Bucket `json:"buckets"`
			ReadAt  time.Time             `json:"read_at"`
		} `json:"response"`
		Provider        string `json:"provider"`
		ContractVersion string `json:"contract_version"`
		InvocationID    string `json:"invocation_id"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("%w: decode: %v", ErrGateway, err)
	}
	if out.Response.ReadAt.IsZero() {
		return nil, fmt.Errorf("%w: the answer has no read time", ErrGateway)
	}
	return &carrierusage.Reading{Buckets: out.Response.Buckets, ReadAt: out.Response.ReadAt, Provider: out.Provider,
		ContractVersion: out.ContractVersion, InvocationID: out.InvocationID}, nil
}
