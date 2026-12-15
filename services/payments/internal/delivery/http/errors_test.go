package http

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"zoikonex/payments/internal/domain/provider"
)

// No real gateway: refuse with 503 PAYMENT_GATEWAY_NOT_CONFIGURED, not retryable,
// and never confuse it with a transient provider outage.
func TestHandleDomainError_GatewayNotConfigured(t *testing.T) {
	h := &HTTPHandler{logger: slog.Default()}
	cases := []struct {
		err       error
		status    int
		code      string
		retryable bool
	}{
		{provider.ErrGatewayNotConfigured, http.StatusServiceUnavailable, "PAYMENT_GATEWAY_NOT_CONFIGURED", false},
		{fmt.Errorf("%w: timeout", provider.ErrProviderUnavailable), http.StatusBadGateway, "PROVIDER_TIMEOUT", true},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		h.handleDomainError(rec, c.err)
		var body struct {
			Code      string `json:"code"`
			Retryable bool   `json:"retryable"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if rec.Code != c.status || body.Code != c.code || body.Retryable != c.retryable {
			t.Errorf("%v: got %d %s retryable=%v, want %d %s retryable=%v",
				c.err, rec.Code, body.Code, body.Retryable, c.status, c.code, c.retryable)
		}
	}
}
