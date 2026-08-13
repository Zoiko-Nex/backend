// Package providergateway is the northbound entry point for the canonical
// provider contract (ED-2026-08 §6 / D-4).
//
// A caller names a canonical OPERATION and sends canonical JSON. It never names a
// provider, a URL, or a provider field. This layer:
//
//  1. resolves which connector serves that capability for the tenant,
//  2. looks up the adapter for that connector's provider,
//  3. has the adapter translate canonical → provider-shaped,
//  4. performs the call through the existing invocation gateway, so the
//     connector's credential, timeout, rate limit, retry policy, certification
//     gate and ledger all still apply,
//  5. has the adapter translate the response back to canonical.
//
// Step 4 is why adapters have no HTTP client of their own. An adapter that made
// its own request would bypass every control in the invocation layer, so it is
// structurally unable to: it returns a description of the call and nothing more.
package providergateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
)

var (
	ErrNoConnector = errors.New("no ACTIVE connector is configured for this capability")
	// ErrAmbiguousProvider is returned when a tenant has more than one active
	// connector for a capability. §6.2: "A second provider for a capability is the
	// trigger for active routing/failover implementation." Until that exists,
	// silently picking one would be a business decision made by iteration order.
	ErrAmbiguousProvider = errors.New("more than one ACTIVE connector serves this capability, and provider routing is not implemented")
)

// Result is a canonical response plus the provenance a caller needs for support
// and reconciliation, without learning the provider's shapes.
type Result struct {
	// Response is the canonical response type for the operation.
	Response any `json:"response"`
	// Provider identifies who served the call. Diagnostic only — a caller must not
	// branch on it, or the abstraction has failed.
	Provider string `json:"provider"`
	// ProviderAPIVersion is the pinned version the adapter used.
	ProviderAPIVersion string `json:"provider_api_version"`
	// ContractVersion is the canonical contract version that served the request.
	ContractVersion string `json:"contract_version"`
	// InvocationID links to the outbound-call ledger row.
	InvocationID string `json:"invocation_id"`
	Attempts     int    `json:"attempts"`
	DurationMs   int    `json:"duration_ms"`
}

// Usecase is the canonical provider gateway port.
type Usecase interface {
	// Authorize performs a canonical payment authorization.
	Authorize(ctx context.Context, req *pc.PaymentAuthorizeRequest) (*Result, error)
	// CalculateTax performs a canonical tax calculation.
	CalculateTax(ctx context.Context, req *pc.TaxCalculateRequest) (*Result, error)
}

type usecase struct {
	connectors connector.ConnectorRepository
	registry   *pc.Registry
	invoker    invocationUC.Usecase
	logger     *slog.Logger
}

func NewUsecase(
	connectors connector.ConnectorRepository,
	registry *pc.Registry,
	invoker invocationUC.Usecase,
	logger *slog.Logger,
) Usecase {
	return &usecase{connectors: connectors, registry: registry, invoker: invoker, logger: logger}
}

func (u *usecase) Authorize(ctx context.Context, req *pc.PaymentAuthorizeRequest) (*Result, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return u.dispatch(ctx, pc.OpPaymentAuthorize, req, func(resp any) error {
		typed, ok := resp.(*pc.PaymentAuthorizeResponse)
		if !ok {
			return pc.NewError(pc.ErrCodeUnmapped,
				fmt.Sprintf("adapter returned %T for a payment authorization", resp), "", "")
		}
		// §6.1: an adapter may transform representation but must not alter the
		// economic amount. Verified rather than trusted.
		return pc.AssertPreserved(req.Amount, typed.Amount)
	})
}

func (u *usecase) CalculateTax(ctx context.Context, req *pc.TaxCalculateRequest) (*Result, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return u.dispatch(ctx, pc.OpTaxCalculate, req, nil)
}

// dispatch is the shared path. verify runs after translation so an operation can
// assert invariants specific to it, such as amount preservation.
func (u *usecase) dispatch(ctx context.Context, op pc.Operation, canonical any, verify func(any) error) (*Result, error) {
	capability, err := pc.CapabilityOf(op)
	if err != nil {
		return nil, err
	}

	conn, err := u.resolveConnector(ctx, capability)
	if err != nil {
		return nil, err
	}

	adapter, err := u.registry.Lookup(capability, conn.ProviderName)
	if err != nil {
		// The connection exists but nothing can speak to it. An operator has
		// registered a provider ZoikoNex has no adapter for.
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("connector %q is registered for provider %q, but no adapter implements %s for it",
				conn.ConnectorName, conn.ProviderName, capability), "", "")
	}
	if !pc.Supports(adapter, op) {
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("provider %q does not support %s", conn.ProviderName, op), "", "")
	}

	call, err := adapter.Build(ctx, op, canonical)
	if err != nil {
		return nil, err
	}

	// Through the invocation gateway, so every existing control still applies.
	// The operation name comes from the adapter but the capability matrix decides
	// whether it may be called at all, which is what keeps an adapter from
	// reaching an unregistered provider endpoint.
	res, invokeErr := u.invoker.Invoke(ctx, invocationUC.Request{
		ConnectorID:    conn.ConnectorID,
		Operation:      call.OperationName,
		PathParams:     call.PathParams,
		Query:          call.Query,
		Headers:        call.Headers,
		Body:           call.Body,
		ContentType:    call.ContentType,
		IdempotencyKey: call.IdempotencyKey,
	})

	// A refusal before the provider was reached (inactive connector, uncertified
	// operation, unresolvable credential, local rate limit) is not a provider
	// outcome and must not be translated as one.
	if res == nil {
		return nil, pc.NewError(pc.ErrCodeProviderUnavailable,
			fmt.Sprintf("call was not attempted: %v", invokeErr), "", "")
	}
	if len(res.Body) == 0 && invokeErr != nil {
		return nil, u.classifyTransport(invokeErr, res)
	}

	// Provider answered: the adapter decides whether that answer is a success, a
	// decline, or a fault. A non-2xx is not automatically an error — a card decline
	// arrives as HTTP 402 and is a business outcome.
	canonicalResp, parseErr := adapter.Parse(ctx, op, res.Status, res.Body)
	if parseErr != nil {
		return nil, parseErr
	}
	if verify != nil {
		if err := verify(canonicalResp); err != nil {
			// Loud: this means the adapter changed a monetary value.
			u.logger.ErrorContext(ctx, "adapter violated the money-preservation rule",
				slog.String("provider", conn.ProviderName),
				slog.String("operation", string(op)),
				slog.String("error", err.Error()))
			return nil, pc.NewError(pc.ErrCodeUnmapped, err.Error(), "", "")
		}
	}

	return &Result{
		Response:           canonicalResp,
		Provider:           conn.ProviderName,
		ProviderAPIVersion: adapter.APIVersion(),
		ContractVersion:    pc.ContractVersion,
		InvocationID:       res.InvocationID,
		Attempts:           res.Attempts,
		DurationMs:         res.DurationMs,
	}, nil
}

// resolveConnector finds the tenant's active connector for a capability.
func (u *usecase) resolveConnector(ctx context.Context, capability pc.Capability) (*connector.Connector, error) {
	all, err := u.connectors.ListByTenant(ctx, tenantFrom(ctx), string(capability), connector.StatusActive)
	if err != nil {
		return nil, err
	}
	switch len(all) {
	case 0:
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("%s: %s", ErrNoConnector.Error(), capability), "", "")
	case 1:
		return &all[0], nil
	default:
		// Refusing beats guessing. Which provider serves a payment is a commercial
		// decision, and picking by list order would make it silently.
		names := make([]string, 0, len(all))
		for _, c := range all {
			names = append(names, c.ProviderName)
		}
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("%s (%s: %v). ED-2026-08 §6.2 makes a second provider the trigger for implementing routing.",
				ErrAmbiguousProvider.Error(), capability, names), "", "")
	}
}

// classifyTransport maps a gateway-level failure onto the canonical taxonomy, so
// a caller sees one error vocabulary whether the fault was ours or the provider's.
func (u *usecase) classifyTransport(err error, res *invocationUC.Result) *pc.Error {
	switch {
	case errors.Is(err, invocationUC.ErrRateLimited):
		return pc.NewError(pc.ErrCodeRateLimited,
			"refused by the connector's own rate limit before reaching the provider", "", err.Error())
	case errors.Is(err, invocationUC.ErrConnectorInactive), errors.Is(err, invocationUC.ErrNoBaseURL):
		return pc.NewError(pc.ErrCodeUnsupported,
			"the connection is not ready to serve traffic", "", err.Error())
	case errors.Is(err, invocationUC.ErrOperationNotFound):
		return pc.NewError(pc.ErrCodeUnsupported,
			"the operation this adapter needs is not registered in the capability matrix", "", err.Error())
	case errors.Is(err, invocationUC.ErrUnsupportedAuth):
		return pc.NewError(pc.ErrCodeUnsupported,
			"the connector's authentication method is not yet supported by the gateway", "", err.Error())
	default:
		return pc.NewError(pc.ErrCodeProviderUnavailable,
			fmt.Sprintf("provider call failed after %d attempt(s)", res.Attempts), "", err.Error())
	}
}
