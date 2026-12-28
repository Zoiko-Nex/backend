// Package customeraccount asks customer-account, which holds each line's
// FCC protections (D08, backend #196), three questions:
//
//   - port-out validation: the MVNO-C host asks ZoikoNex synchronously, and
//     this client carries the question and the code back. Any failure is an
//     error, and the callback usecase answers its fallback, never 7A.
//   - SIM-change check: before a SIM change is sent to a carrier. Any failure
//     is an error, and the invocation is refused.
//   - cancellation check: the same, before a line is cancelled at a carrier.
//
// It authenticates as integration-ecosystem's platform service account
// (client credentials at identity-tenancy) and names the tenant in X-Tenant-ID.
package customeraccount

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"

	domcb "zoikonex/integration-ecosystem/internal/domain/callback"
	"zoikonex/integration-ecosystem/internal/usecase/invocation"
	linealertUC "zoikonex/integration-ecosystem/internal/usecase/linealert"
)

// Config is where customer-account and the token endpoint are, and the
// service account's client credentials.
type Config = serviceclient.Config

// Client implements domcb.PortOutValidator, invocation.SIMChangeChecker and
// invocation.CancellationChecker over HTTP.
type Client struct{ svc *serviceclient.Client }

// New builds the client. The HTTP timeout bounds the whole synchronous
// answer, so it is kept short (serviceclient's default).
func New(cfg Config, client *http.Client) *Client {
	return &Client{svc: serviceclient.New(cfg, client)}
}

var (
	_ domcb.PortOutValidator         = (*Client)(nil)
	_ invocation.SIMChangeChecker    = (*Client)(nil)
	_ invocation.CancellationChecker = (*Client)(nil)
)

// ValidatePortOut asks customer-account for the code to answer.
func (v *Client) ValidatePortOut(ctx context.Context, req domcb.PortOutRequest) (string, error) {
	var out struct {
		Code string `json:"code"`
	}
	err := v.post(ctx, req.TenantID, "/v1/port-out-validations", map[string]string{
		"connector_id": req.ConnectorID, "msisdn": req.MSISDN, "account_number": req.AccountNumber,
		"pin": req.Password, "zip": req.ZIP, "name": req.Name,
	}, &out)
	if err != nil {
		return "", fmt.Errorf("port-out validation: %w", err)
	}
	if out.Code == "" {
		return "", errors.New("port-out validation: customer-account returned no code")
	}
	return out.Code, nil
}

// CheckSIMChange asks customer-account whether a SIM change may be sent for
// a line. Only an explicit ALLOWED allows it.
func (v *Client) CheckSIMChange(ctx context.Context, tenantID, connectorID, msisdn string) (invocation.LineCheckAnswer, error) {
	return v.lineCheck(ctx, tenantID, "/v1/sim-change-checks", map[string]string{
		"connector_id": connectorID, "msisdn": msisdn,
	}, "SIM-change check")
}

// ConfirmSIMChange rechecks an allowed check right before the carrier call.
func (v *Client) ConfirmSIMChange(ctx context.Context, tenantID, requestID string) (invocation.LineCheckAnswer, error) {
	return v.lineCheck(ctx, tenantID, "/v1/sim-change-checks/"+url.PathEscape(requestID)+"/confirm",
		map[string]string{}, "SIM-change recheck")
}

// CheckCancellation asks customer-account whether a line may be cancelled.
func (v *Client) CheckCancellation(ctx context.Context, tenantID, connectorID, msisdn string) (invocation.LineCheckAnswer, error) {
	return v.lineCheck(ctx, tenantID, "/v1/line-cancellation-checks", map[string]string{
		"connector_id": connectorID, "msisdn": msisdn,
	}, "cancellation check")
}

// ConfirmCancellation rechecks an allowed check right before the carrier call.
func (v *Client) ConfirmCancellation(ctx context.Context, tenantID, requestID string) (invocation.LineCheckAnswer, error) {
	return v.lineCheck(ctx, tenantID, "/v1/line-cancellation-checks/"+url.PathEscape(requestID)+"/confirm",
		map[string]string{}, "cancellation recheck")
}

func (v *Client) lineCheck(ctx context.Context, tenantID, path string, body any, what string) (invocation.LineCheckAnswer, error) {
	var out struct {
		Code      string `json:"code"`
		Reason    string `json:"reason"`
		RequestID string `json:"request_id"`
	}
	if err := v.post(ctx, tenantID, path, body, &out); err != nil {
		return invocation.LineCheckAnswer{}, fmt.Errorf("%s: %w", what, err)
	}
	switch out.Code {
	case "ALLOWED":
		return invocation.LineCheckAnswer{Allowed: true, Reason: out.Reason, RequestID: out.RequestID}, nil
	case "DENIED":
		return invocation.LineCheckAnswer{Allowed: false, Reason: out.Reason, RequestID: out.RequestID}, nil
	}
	return invocation.LineCheckAnswer{}, fmt.Errorf("%s: unexpected answer %q", what, out.Code)
}

// AlertEmail returns the verified email of the customer holding a line, for
// the email fallback of an undelivered SMS alert (D08 A3.3). The number goes
// in the body, never the URL.
func (v *Client) AlertEmail(ctx context.Context, tenantID, msisdn string) (string, error) {
	var out struct {
		Email string `json:"email"`
	}
	err := v.post(ctx, tenantID, "/v1/line-alert-contact-lookups", map[string]string{"msisdn": msisdn}, &out)
	// Any other 404 (an older customer-account without the route) stays an error.
	var se *serviceclient.StatusError
	if errors.As(err, &se) && se.Status == http.StatusNotFound && se.Code == "NO_ALERT_CONTACT" {
		return "", linealertUC.ErrNoContact
	}
	if err != nil {
		return "", fmt.Errorf("alert contact lookup: %w", err)
	}
	if out.Email == "" {
		return "", linealertUC.ErrNoContact
	}
	return out.Email, nil
}

// AlertWithheld asks whether the line has a Safe Connections hold
// (POST /v1/line-alert-hold-checks). An answer without the field is an error,
// never "no hold".
func (v *Client) AlertWithheld(ctx context.Context, tenantID, msisdn string) (bool, error) {
	var out struct {
		Withhold *bool `json:"withhold"`
	}
	if err := v.post(ctx, tenantID, "/v1/line-alert-hold-checks", map[string]string{"msisdn": msisdn}, &out); err != nil {
		return false, fmt.Errorf("alert hold check: %w", err)
	}
	if out.Withhold == nil {
		return false, errors.New("alert hold check: the answer has no withhold field")
	}
	return *out.Withhold, nil
}

func (v *Client) post(ctx context.Context, tenantID, path string, body, out any) error {
	return v.svc.Do(ctx, http.MethodPost, tenantID, path, body, out)
}
