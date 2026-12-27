package credential

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// StoreAlert is the alert attribute on every credential store report, so a
// log-based alert rule can match it without parsing the message.
const StoreAlert = "CREDENTIAL_STORE_UNAVAILABLE"

// ErrStoreUnavailable is the only detail the public health endpoint shows; the
// cause goes to the log.
var ErrStoreUnavailable = errors.New("credential store unavailable")

// StoreMonitor watches whether Vault can serve credentials (#220).
//
// Vault starts sealed after every restart, and while it is sealed no connector
// login can be read although every other dependency is up.
type StoreMonitor struct {
	addr   string
	client *http.Client
	logger *slog.Logger
	down   bool
}

// NewStoreMonitor returns nil when Vault is not configured, matching
// NewTokenRenewer.
func NewStoreMonitor(vaultAddr string, client *http.Client, logger *slog.Logger) *StoreMonitor {
	if vaultAddr == "" {
		return nil
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &StoreMonitor{addr: strings.TrimRight(vaultAddr, "/"), client: client, logger: logger}
}

// status asks Vault's own health endpoint, which needs no token.
func (m *StoreMonitor) status(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.addr+"/v1/sys/health?standbyok=true", nil)
	if err != nil {
		return err
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return fmt.Errorf("vault unreachable: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusServiceUnavailable:
		return errors.New("vault is sealed; it must be unsealed after every restart")
	case http.StatusNotImplemented:
		return errors.New("vault is not initialised")
	default:
		return fmt.Errorf("vault health returned status %d", resp.StatusCode)
	}
}

// Check is the health probe.
func (m *StoreMonitor) Check(ctx context.Context) error {
	if m.status(ctx) != nil {
		return ErrStoreUnavailable
	}
	return nil
}

// Run checks the store on an interval until ctx is cancelled. A failure is
// reported as P1 on every check until the store answers again.
func (m *StoreMonitor) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		m.report(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *StoreMonitor) report(ctx context.Context) {
	err := m.status(ctx)
	if ctx.Err() != nil {
		return // shutting down, not an outage
	}
	switch {
	case err != nil:
		m.logger.ErrorContext(ctx, "credential store unavailable; no connector login can be read",
			slog.String("severity", "P1"), slog.String("alert", StoreAlert), slog.String("error", err.Error()))
	case m.down:
		m.logger.InfoContext(ctx, "credential store available again")
	}
	m.down = err != nil
}
