// Package vaulttoken keeps a service's HashiCorp Vault token alive.
package vaulttoken

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// TokenRenewer keeps the service's Vault token alive.
//
// The connector token is issued with a finite TTL — 768h (~32 days) under
// Vault's default max_lease_ttl. It is renewable, but nothing was renewing it,
// so the whole credential path had a fuse on it: on expiry every read and write
// starts answering 403, connector onboarding stops, and the failure looks
// exactly like the policy misconfiguration we have already spent a day on.
// Worse, it would land without any change on our side to point at.
//
// Vault's renew-self extends the lease from now by the token's period, so
// renewing well before expiry is safe and idempotent. The renewer wakes at a
// third of the remaining TTL: frequent enough that two consecutive failures
// still leave a third of the window to notice and intervene, infrequent enough
// that a 32-day token means roughly weekly calls rather than a busy loop.
//
// It never touches the token value. A renewal extends the existing lease, so
// there is nothing to swap into the resolver, and no window where half the
// service holds an old token.
type TokenRenewer struct {
	addr   string
	token  string
	client *http.Client
	logger *slog.Logger
}

// NewTokenRenewer returns nil when Vault is not configured, matching NewWriter:
// a deployment without Vault has nothing to renew and must not log about it.
func NewTokenRenewer(vaultAddr, vaultToken string, client *http.Client, logger *slog.Logger) *TokenRenewer {
	if vaultAddr == "" || vaultToken == "" {
		return nil
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &TokenRenewer{
		addr:   strings.TrimRight(vaultAddr, "/"),
		token:  vaultToken,
		client: client,
		logger: logger,
	}
}

// tokenTTL reads the remaining lease on our own token.
type tokenTTL struct {
	ttl       time.Duration
	renewable bool
}

func (r *TokenRenewer) lookupSelf(ctx context.Context) (tokenTTL, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.addr+"/v1/auth/token/lookup-self", nil)
	if err != nil {
		return tokenTTL{}, err
	}
	req.Header.Set("X-Vault-Token", r.token)

	resp, err := r.client.Do(req)
	if err != nil {
		return tokenTTL{}, fmt.Errorf("vault lookup-self: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return tokenTTL{}, fmt.Errorf("vault lookup-self returned status %d", resp.StatusCode)
	}

	var body struct {
		Data struct {
			TTL       int64 `json:"ttl"`
			Renewable bool  `json:"renewable"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return tokenTTL{}, fmt.Errorf("decode vault lookup-self: %w", err)
	}
	return tokenTTL{ttl: time.Duration(body.Data.TTL) * time.Second, renewable: body.Data.Renewable}, nil
}

func (r *TokenRenewer) renewSelf(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.addr+"/v1/auth/token/renew-self", nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Vault-Token", r.token)

	resp, err := r.client.Do(req)
	if err != nil {
		return fmt.Errorf("vault renew-self: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		// A 403 here means the token is not renewable or has already expired.
		// Both need a human to issue a new one, so it is reported as such
		// rather than retried into the ground.
		return fmt.Errorf("vault renew-self returned status %d", resp.StatusCode)
	}
	return nil
}

// Run renews the token until ctx is cancelled. Intended to be started in a
// goroutine at boot and left alone.
//
// Deliberately not fatal on failure. The token is still valid for whatever
// remains of its lease, so exiting the process on a failed renewal would turn a
// warning with days of runway into an immediate outage. It logs at ERROR and
// tries again on the next tick; the operator has until expiry to act.
func (r *TokenRenewer) Run(ctx context.Context) {
	const (
		minWait = time.Minute
		maxWait = 12 * time.Hour
	)

	for {
		wait := 6 * time.Hour

		info, err := r.lookupSelf(ctx)
		switch {
		case err != nil:
			r.logger.ErrorContext(ctx, "vault token lookup failed; will retry",
				slog.String("error", err.Error()))
		case !info.renewable:
			// Nothing this process can do about it. Said once per tick, at WARN,
			// because it is a provisioning decision rather than a fault.
			r.logger.WarnContext(ctx, "vault token is NOT renewable — it will expire and must be replaced by hand",
				slog.Duration("ttl_remaining", info.ttl))
		case info.ttl <= 0:
			r.logger.ErrorContext(ctx, "vault token has no remaining TTL — credential operations will fail until it is replaced")
		default:
			if err := r.renewSelf(ctx); err != nil {
				r.logger.ErrorContext(ctx, "vault token renewal failed; the token is still valid for its remaining lease",
					slog.Duration("ttl_remaining", info.ttl),
					slog.String("error", err.Error()))
			} else {
				r.logger.InfoContext(ctx, "vault token renewed", slog.Duration("ttl_before_renewal", info.ttl))
			}
			// A third of the remaining window: two consecutive failures still
			// leave a third of it to notice and act.
			wait = info.ttl / 3
		}

		if wait < minWait {
			wait = minWait
		}
		if wait > maxWait {
			wait = maxWait
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
