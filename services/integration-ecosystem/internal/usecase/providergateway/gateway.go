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
	"strings"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
)

var (
	ErrNoConnector = errors.New("no ACTIVE connector is configured for this capability")
	// ErrAmbiguousProvider is returned when a tenant has more than one connector
	// for a capability and brand routing cannot narrow them to exactly one.
	// Picking one anyway would be a commercial decision made by iteration order.
	ErrAmbiguousProvider = errors.New("more than one connector serves this capability, and brand routing could not select exactly one")
)

// zeroBrand is the brand_id a connector carries when it was registered without
// one (integration.connectors.brand_id DEFAULT). Such a connector is the
// tenant-wide default for its capability.
const zeroBrand = "00000000-0000-0000-0000-000000000000"

// Selection methods, recorded on the audit log line for every resolution.
const (
	selectedSingle             = "single_candidate"
	selectedBrandMatch         = "brand_match"
	selectedBrandAuthorization = "brand_authorization"
	selectedTenantDefault      = "tenant_default"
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
	// UAT is true when the call ran on a connector in UAT on production
	// (ZN-INT-IDD-001 §15): confined to registered test subscribers.
	UAT bool `json:"uat,omitempty"`
	// Replayed is true when an earlier request with the same Idempotency-Key
	// already went to the provider: nothing was sent this time, and the outcome
	// is read with the operation's status, not from this answer.
	Replayed bool `json:"replayed,omitempty"`
}

// Usecase is the canonical provider gateway port.
type Usecase interface {
	// Authorize performs a canonical payment authorization.
	Authorize(ctx context.Context, req *pc.PaymentAuthorizeRequest) (*Result, error)
	// CalculateTax performs a canonical tax calculation.
	CalculateTax(ctx context.Context, req *pc.TaxCalculateRequest) (*Result, error)
	// GetSubscriber reads a subscriber's provisioning state. Read-only.
	GetSubscriber(ctx context.Context, req *pc.SubscriberGetRequest) (*Result, error)
	// GetSubscriberUsage reads a line's allowance buckets (provisioning.subscriber.usage).
	GetSubscriberUsage(ctx context.Context, req *pc.SubscriberUsageRequest) (*Result, error)
	// GetESIMCode reads the code a phone scans to install one eSIM.
	GetESIMCode(ctx context.Context, req *pc.ESIMCodeRequest) (*Result, error)
	// GetDevice reads a device's network capabilities. Read-only.
	GetDevice(ctx context.Context, req *pc.DeviceGetRequest) (*Result, error)
	// ActivateSIM sends a SIM activation, once per Idempotency-Key. Its answer
	// is acceptance only (Confirmed is always false); ActivationStatus confirms.
	ActivateSIM(ctx context.Context, req *pc.SIMActivateRequest) (*Result, error)
	// ActivationStatus reports what is known of an activation, by its key, and
	// whether authoritative provider evidence confirms it.
	ActivationStatus(ctx context.Context, req *pc.ActivationStatusRequest) (*pc.ActivationStatus, error)
	// ChangeLine suspends, restores, terminates, or changes the SIM or plan of a
	// line, once per Idempotency-Key. Acceptance only; LineChangeStatus confirms.
	ChangeLine(ctx context.Context, req *pc.LineChangeRequest) (*Result, error)
	// LineChangeStatus reports what became of a change, by its key.
	LineChangeStatus(ctx context.Context, req *pc.LineChangeStatusRequest) (*pc.ActivationStatus, error)
	// ValidateSIMActivationMapping compares the provider values an activation
	// would resolve with expected codes, read-only (issue #230).
	ValidateSIMActivationMapping(ctx context.Context, req *pc.SIMActivationMappingCheck) (*pc.SIMActivationMappingResult, error)
	// SIMActivationReadiness reports, read-only, whether the caller's brand can
	// take a verified retail activation (issue #230 deployment gate).
	SIMActivationReadiness(ctx context.Context) (*pc.SIMActivationReadiness, error)
}

type usecase struct {
	connectors connector.ConnectorRepository
	registry   *pc.Registry
	invoker    invocationUC.Usecase
	logger     *slog.Logger
	// brandAuths lets a sub-brand route to another brand's connector when the
	// carrier authorised it (ZN-INT-IDD-001 §3). Optional: when nil, that routing
	// step is skipped and only exact-brand and tenant-default selection apply.
	brandAuths guardrail.BrandAuthorizationRepository
	now        func() time.Time
	// broadbandWrites enables the FIXED_BROADBAND writes. Off unless the
	// gateway is built WithBroadbandWrites with a non-nil contacts, which
	// resolves an order's site contact. broadbandWritesRefused records that
	// writes were asked for without one, so NewUsecase can report it.
	broadbandWrites        bool
	broadbandWritesRefused bool
	contacts               pc.SiteContactResolver
	// operations and hasher serve ActivationStatus (WithActivationTracking).
	operations invocation.OperationReader
	hasher     *guardrail.Hasher
	// readiness checks the credential store for SIMActivationReadiness
	// (WithCredentialReadiness).
	readiness domcred.ReadinessChecker
}

// Option configures optional gateway dependencies.
type Option func(*usecase)

// WithBrandAuthorizations enables routing a sub-brand to a connector it holds an
// active, unexpired brand authorization for. It reuses the same repository and
// semantics the invocation guardrail enforces on writes.
func WithBrandAuthorizations(repo guardrail.BrandAuthorizationRepository) Option {
	return func(u *usecase) { u.brandAuths = repo }
}

func NewUsecase(
	connectors connector.ConnectorRepository,
	registry *pc.Registry,
	invoker invocationUC.Usecase,
	logger *slog.Logger,
	opts ...Option,
) Usecase {
	u := &usecase{connectors: connectors, registry: registry, invoker: invoker, logger: logger, now: time.Now}
	for _, opt := range opts {
		opt(u)
	}
	if u.broadbandWritesRefused && !u.broadbandWrites && logger != nil {
		logger.Error("broadband writes were requested without a site contact resolver; they stay disabled")
	}
	return u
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

func (u *usecase) GetSubscriber(ctx context.Context, req *pc.SubscriberGetRequest) (*Result, error) {
	if req == nil {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest, "a subscriber lookup requires a request body", "", "")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return u.dispatch(ctx, pc.OpSubscriberGet, req, func(resp any) error {
		if _, ok := resp.(*pc.SubscriberGetResponse); !ok {
			return pc.NewError(pc.ErrCodeUnmapped,
				fmt.Sprintf("adapter returned %T for a subscriber lookup", resp), "", "")
		}
		return nil
	})
}

func (u *usecase) GetSubscriberUsage(ctx context.Context, req *pc.SubscriberUsageRequest) (*Result, error) {
	if req == nil {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest, "a usage read requires a request body", "", "")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return u.dispatch(ctx, pc.OpSubscriberUsage, req, func(resp any) error {
		if _, ok := resp.(*pc.SubscriberUsageResponse); !ok {
			return pc.NewError(pc.ErrCodeUnmapped,
				fmt.Sprintf("adapter returned %T for a usage read", resp), "", "")
		}
		return nil
	})
}

func (u *usecase) GetESIMCode(ctx context.Context, req *pc.ESIMCodeRequest) (*Result, error) {
	if req == nil {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest, "an eSIM code read requires a request body", "", "")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return u.dispatch(ctx, pc.OpESIMCode, req, func(resp any) error {
		if _, ok := resp.(*pc.ESIMCode); !ok {
			return pc.NewError(pc.ErrCodeUnmapped, fmt.Sprintf("adapter returned %T for an eSIM code", resp), "", "")
		}
		return nil
	})
}

func (u *usecase) GetDevice(ctx context.Context, req *pc.DeviceGetRequest) (*Result, error) {
	if req == nil {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest, "a device lookup requires a request body", "", "")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return u.dispatch(ctx, pc.OpDeviceGet, req, func(resp any) error {
		if _, ok := resp.(*pc.DeviceInfo); !ok {
			return pc.NewError(pc.ErrCodeUnmapped,
				fmt.Sprintf("adapter returned %T for a device lookup", resp), "", "")
		}
		return nil
	})
}

// dispatch is the shared path. verify runs after translation so an operation can
// assert invariants specific to it, such as amount preservation.
func (u *usecase) dispatch(ctx context.Context, op pc.Operation, canonical any, verify func(any) error) (*Result, error) {
	capability, conn, adapter, err := u.bindAdapter(ctx, op)
	if err != nil {
		return nil, err
	}
	// Issue #230: expected provider codes are verified by the adapter's own
	// resolution inside Build. An adapter that cannot resolve without sending
	// cannot verify them, so the activation is refused rather than sent
	// unverified.
	if req, ok := canonical.(*pc.SIMActivateRequest); ok && req.HasExpectedCodes() {
		if _, ok := adapter.(pc.SIMActivationResolver); !ok {
			return nil, pc.NewError(pc.ErrCodeUnsupported,
				fmt.Sprintf("provider %q cannot verify expected provider codes; the activation is refused", conn.ProviderName), "", "")
		}
	}

	call, err := adapter.Build(ctx, op, canonical)
	if err != nil {
		return nil, err
	}
	return u.invokeBuilt(ctx, op, capability, conn, adapter, canonical, call, verify)
}

// bindAdapter is everything dispatch decides before building a provider call:
// which operations the gateway exposes, the tenant's connector, the adapter
// that speaks to it, and the adapter bound to that connector's mappings. The
// read-only activation-mapping validation uses it too, so it resolves through
// exactly the adapter an activation would (issue #230).
func (u *usecase) bindAdapter(ctx context.Context, op pc.Operation) (pc.Capability, *connector.Connector, pc.Adapter, error) {
	capability, err := pc.CapabilityOf(op)
	if err != nil {
		return "", nil, nil, err
	}
	if capability == pc.CapabilityFixedBroadband {
		// Broadband reads are dispatchable. Writes (address registration,
		// appointment booking, order submission) are refused unless the gateway
		// was built WithBroadbandWrites, and qualification is refused always:
		// its side effect is unconfirmed, so it is neither a read nor a write.
		if err := u.broadbandDispatchable(op); err != nil {
			return "", nil, nil, err
		}
	}

	conn, err := u.resolveConnector(ctx, capability, op)
	if err != nil {
		return "", nil, nil, err
	}

	adapter, err := u.registry.Lookup(capability, conn.ProviderName)
	if err != nil {
		// The connection exists but nothing can speak to it. An operator has
		// registered a provider ZoikoNex has no adapter for.
		return "", nil, nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("connector %q is registered for provider %q, but no adapter implements %s for it",
				conn.ConnectorName, conn.ProviderName, capability), "", "")
	}
	if !pc.Supports(adapter, op) {
		return "", nil, nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("provider %q does not support %s", conn.ProviderName, op), "", "")
	}
	// An adapter whose translation depends on per-connector mappings is bound to
	// the resolved connector for this call only.
	if bound, ok := adapter.(pc.ConnectionBound); ok {
		adapter = bound.ForConnector(conn.ConnectorID)
	}

	return capability, conn, adapter, nil
}

// invokeBuilt sends a built call through the invocation gateway and translates
// the answer. Unchanged from dispatch's original tail.
func (u *usecase) invokeBuilt(ctx context.Context, op pc.Operation, capability pc.Capability, conn *connector.Connector,
	adapter pc.Adapter, canonical any, call *pc.ProviderCall, verify func(any) error) (*Result, error) {
	// Through the invocation gateway, so every existing control still applies.
	// The operation name comes from the adapter but the capability matrix decides
	// whether it may be called at all, which is what keeps an adapter from
	// reaching an unregistered provider endpoint.
	// Marked as the canonical gateway's call: operations a provider reserves for
	// this path (broadband writes) are refused on any other.
	res, invokeErr := u.invoker.Invoke(invocationUC.WithCanonicalDispatch(ctx), invocationUC.Request{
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
		// An earlier request with the same key may still be running, or was
		// interrupted after it claimed the key: either may have reached the
		// provider, so neither is "not attempted".
		if errors.Is(invokeErr, invocationUC.ErrIdempotencyOutcomeUnknown) ||
			errors.Is(invokeErr, invocationUC.ErrIdempotencyInProgress) {
			return nil, u.redact(capability, u.classifyTransport(invokeErr, &invocationUC.Result{}))
		}
		return nil, u.redact(capability, pc.NewError(pc.ErrCodeProviderUnavailable,
			fmt.Sprintf("call was not attempted: %v", invokeErr), "", ""))
	}
	if res.Replayed && capability == pc.CapabilityProvisioning && pc.MutatesProvisioningState(op) {
		// The first request with this key already reached the provider. Its
		// answer is not kept (bodies never are), and nothing was sent now, so
		// the caller is told only that: the outcome is the status read's.
		return &Result{
			Response:           &pc.ProvisioningResult{State: pc.ServicePending, ProviderReference: res.ProviderTransactionID},
			Provider:           conn.ProviderName,
			ProviderAPIVersion: adapter.APIVersion(),
			ContractVersion:    pc.ContractVersion,
			InvocationID:       res.InvocationID,
			Attempts:           res.Attempts,
			DurationMs:         res.DurationMs,
			UAT:                res.UAT,
			Replayed:           true,
		}, nil
	}
	if res.Replayed && (op == pc.OpBroadbandOrderSubmit || op == pc.OpBroadbandAddressRegister) {
		var resp any
		var err error
		if op == pc.OpBroadbandOrderSubmit {
			resp, err = replayedOrder(res, invokeErr, canonical)
		} else {
			resp, err = replayedRegistration(res, invokeErr)
		}
		if err != nil {
			return nil, err
		}
		return &Result{
			Response:           resp,
			Provider:           conn.ProviderName,
			ProviderAPIVersion: adapter.APIVersion(),
			ContractVersion:    pc.ContractVersion,
			InvocationID:       res.InvocationID,
			Attempts:           res.Attempts,
			DurationMs:         res.DurationMs,
			UAT:                res.UAT,
			Replayed:           true,
		}, nil
	}
	// The connection failed after the write may have been delivered, and the
	// invocation layer recorded that as OUTCOME_UNKNOWN: live, or replayed
	// from the key's recorded result. Never PROVIDER_UNAVAILABLE, which tells
	// the caller a retry is safe. A 4xx the provider did send stands, even if
	// its body could not be read: the adapter classifies it by its status.
	refusedThenCut := false
	if invokeErr != nil && res.Outcome == invocation.OutcomeOutcomeUnknown {
		if res.Status < 400 || res.Status >= 500 {
			return nil, u.redact(capability, pc.NewError(pc.ErrCodeOutcomeUnknown,
				"the write may have reached the provider before the connection failed; its outcome is unknown. Query the provider's state, and do not repeat the write under a new idempotency key", "", ""))
		}
		refusedThenCut = true
	}
	if len(res.Body) == 0 && invokeErr != nil && !refusedThenCut {
		return nil, u.redact(capability, u.classifyTransport(invokeErr, res))
	}

	// Provider answered: the adapter decides whether that answer is a success, a
	// decline, or a fault. A non-2xx is not automatically an error — a card decline
	// arrives as HTTP 402 and is a business outcome.
	var canonicalResp any
	var parseErr error
	if interpreted, ok := adapter.(pc.InterpretedParser); ok {
		// The invocation gateway already classified this answer against the
		// connector's result-code registry and recorded that on the ledger. The
		// adapter reads that classification rather than making its own, so the two
		// cannot disagree.
		interp, ok := interpretationOf(res)
		if !ok {
			return nil, pc.NewError(pc.ErrCodeUnmapped,
				"the provider answer was not interpreted against the connector's result-code registry", "", "")
		}
		canonicalResp, parseErr = interpreted.ParseInterpreted(ctx, op, interp, res.Status, res.Body)
	} else {
		canonicalResp, parseErr = adapter.Parse(ctx, op, res.Status, res.Body)
	}
	if parseErr != nil {
		return nil, u.redact(capability, parseErr)
	}
	if verify != nil {
		if err := verify(canonicalResp); err != nil {
			// Loud: this means the adapter changed a monetary value or returned the
			// wrong canonical type.
			u.logger.ErrorContext(ctx, "adapter violated the canonical contract",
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
		UAT:                res.UAT,
	}, nil
}

// replayedOrder answers an order submission that repeats an earlier one under
// the same idempotency key. Nothing was sent now, and the provider's answer
// was not kept (bodies never are), so the answer is rebuilt from what the
// ledger recorded. The order is reported accepted only when the first
// submission succeeded and recorded the provider's order id, which an
// interpreter records only for an accepted order that echoed our reference
// (BT Wholesale: Interpreter.SentTransactionID). Anything else is
// OUTCOME_UNKNOWN: the first submission may have reached the provider, and
// only the provider can say what it did. The requested completion date was
// in the unkept answer and is not reported.
func replayedOrder(res *invocationUC.Result, invokeErr error, canonical any) (*pc.OrderSubmitResponse, error) {
	sub, _ := canonical.(*pc.OrderSubmission)
	orderID := strings.TrimSpace(res.ProviderTransactionID)
	if invokeErr != nil || res.Outcome != invocation.OutcomeSuccess || res.Status < 200 || res.Status >= 300 ||
		orderID == "" || sub == nil || sub.Request == nil {
		return nil, pc.NewError(pc.ErrCodeOutcomeUnknown,
			"this order submission repeats an earlier one with the same idempotency key, and the earlier one was not recorded as accepted; nothing was sent now, so reconcile with the provider before placing the order again", "", "")
	}
	return &pc.OrderSubmitResponse{
		OrderReference:         strings.TrimSpace(sub.Request.OrderReference),
		ProviderOrderReference: orderID,
		State:                  pc.OrderAcknowledged,
		Accepted:               true,
	}, nil
}

// replayedRegistration answers an address registration that repeats an
// earlier one under the same idempotency key. Nothing was sent now. The site
// address is reported only when the first registration succeeded and its
// answer's site address id was kept for replay (Result.ReplayReference, read
// by the interpreter from a successful answer only). The postal address BT
// answered with was not kept, so it is not reported. Anything else is
// OUTCOME_UNKNOWN: the first registration may have reached the provider.
func replayedRegistration(res *invocationUC.Result, invokeErr error) (*pc.AddressRegisterResponse, error) {
	siteID := strings.TrimSpace(res.ReplayReference)
	if invokeErr != nil || res.Outcome != invocation.OutcomeSuccess || res.Status < 200 || res.Status >= 300 || siteID == "" {
		return nil, pc.NewError(pc.ErrCodeOutcomeUnknown,
			"this address registration repeats an earlier one with the same idempotency key, and the earlier one was not recorded as successful with a site address; nothing was sent now, so reconcile with the provider before registering the address again", "", "")
	}
	return &pc.AddressRegisterResponse{SiteAddress: pc.SiteAddressRef{SiteAddressID: siteID}}, nil
}

// interpretationOf rebuilds the registry classification the invocation gateway
// recorded. False when nothing was interpreted — no interpreter is registered for
// the provider — in which case the answer must not be read at all.
func interpretationOf(r *invocationUC.Result) (resultcode.Interpretation, bool) {
	if r == nil || r.OutcomeClass == "" {
		return resultcode.Interpretation{}, false
	}
	return resultcode.Interpretation{
		Outcome:            r.Outcome,
		Class:              resultcode.Class(r.OutcomeClass),
		Code:               r.ProviderCode,
		Message:            r.ProviderMessage,
		ActionToFix:        r.ActionToFix,
		RequiresEscalation: r.RequiresEscalation,
		WarningCodes:       r.WarningCodes,
		Retryable:          r.Retryable,
	}, true
}

// redact masks subscriber identifiers (MSISDN, ICCID, IMEI) a provider echoed
// into an error, keeping the last four digits. Provisioning only: those
// identifiers are personal data (INT-DPR-006), and payment and tax messages are
// left exactly as they were.
func (u *usecase) redact(c pc.Capability, err error) error {
	if c != pc.CapabilityProvisioning || err == nil {
		return err
	}
	var canonical *pc.Error
	if !errors.As(err, &canonical) {
		return err
	}
	masked := *canonical
	masked.Message = invocationUC.MaskIdentifiers(canonical.Message)
	masked.ProviderMessage = invocationUC.MaskIdentifiers(canonical.ProviderMessage)
	return &masked
}

// resolveConnector finds the tenant's connector for a capability.
//
// ACTIVE connectors serve every operation. A provisioning READ, a SIM
// activation and a line change may additionally be served by a SANDBOX connector in UAT on
// production (uat_mode PRODUCTION_TEST_SUBSCRIBERS — MVNOC Nexus has no sandbox,
// ZN-INT-IDD-001 §15). The invocation gateway re-checks that independently and
// confines the call to registered test subscribers — an activation names its
// ICCID, which must be a registered test SIM — so this can only narrow what it
// permits.
func (u *usecase) resolveConnector(ctx context.Context, c pc.Capability, op pc.Operation) (*connector.Connector, error) {
	tenant := tenantFrom(ctx)
	all, err := u.connectors.ListByTenant(ctx, tenant, string(c), connector.StatusActive)
	if err != nil {
		return nil, err
	}
	if c == pc.CapabilityProvisioning {
		sandbox, err := u.connectors.ListByTenant(ctx, tenant, string(c), connector.StatusSandbox)
		if err != nil {
			return nil, err
		}
		for _, s := range sandbox {
			if s.UATMode == guardrail.UATProductionTestSubscribers {
				all = append(all, s)
			}
		}
	}
	if len(all) == 0 {
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("%s: %s", ErrNoConnector.Error(), c), "", "")
	}

	brand := callerBrand(ctx)
	conn, method, err := u.selectConnector(ctx, all, brand)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		// Refusing beats guessing. Which provider serves a payment is a commercial
		// decision, and picking by list order would make it silently. The same
		// holds for an ACTIVE and a UAT connection side by side for one brand:
		// which one a read reaches decides whether production data is touched.
		names := make([]string, 0, len(all))
		for _, cand := range all {
			names = append(names, cand.ProviderName)
		}
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("%s (%s, brand %q: %v). Give each connector its own brand, an active brand authorization, or leave exactly one tenant-wide default.",
				ErrAmbiguousProvider.Error(), c, brand, names), "", "")
	}

	if conn.Status == connector.StatusSandbox && !uatVerifiable(op) {
		// UAT on production is confined to registered test subscribers. A
		// device lookup names an IMEI or TAC, which the test-subscriber
		// allowlist cannot validate, so it is refused before dispatch rather
		// than let through as "names no subscriber".
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("%s is not permitted while the connection is in UAT: the request cannot be validated against the registered test-subscriber allowlist", op), "", "")
	}

	// Audit trail for the routing decision. Identifiers only — the connector
	// record carries a vault path, never a credential, and neither is logged.
	u.logger.InfoContext(ctx, "provider connector selected",
		slog.String("selection_method", method),
		slog.String("capability", string(c)),
		slog.String("operation", string(op)),
		slog.String("connector_id", conn.ConnectorID),
		slog.String("provider", conn.ProviderName),
		slog.String("tenant_id", tenant),
		slog.String("brand_id", brand),
		slog.Int("candidates", len(all)))
	return conn, nil
}

// selectConnector applies the brand routing rule (issue #66) to the candidates.
//
// One candidate is returned as it is, with no brand filtering, which keeps every
// single-provider tenant on exactly the behaviour it had before routing existed.
// With more than one, the first of these steps that matches anything decides:
//
//  1. a connector registered to the caller's brand;
//  2. a connector the caller's brand holds an active brand authorization for;
//  3. the tenant-wide default (a connector with no brand).
//
// A step that matches exactly one connector selects it. A step that matches more
// than one is ambiguous and stops there rather than falling through, as does
// matching nothing at all: a nil connector with a nil error means ambiguous.
func (u *usecase) selectConnector(ctx context.Context, all []connector.Connector, brand string) (*connector.Connector, string, error) {
	if len(all) == 1 {
		return &all[0], selectedSingle, nil
	}

	if brand != "" {
		var exact []*connector.Connector
		for i := range all {
			if !isTenantDefault(&all[i]) && sameID(all[i].BrandID, brand) {
				exact = append(exact, &all[i])
			}
		}
		if len(exact) > 0 {
			return only(exact), selectedBrandMatch, nil
		}

		if u.brandAuths != nil {
			var authorized []*connector.Connector
			for i := range all {
				// Authorizations are granted on a brand's own connector to a
				// sub-brand; a tenant-wide default is reached in step 3 anyway.
				if isTenantDefault(&all[i]) {
					continue
				}
				ok, err := u.brandAuths.Authorized(ctx, all[i].ConnectorID, brand, u.now())
				if err != nil {
					return nil, "", fmt.Errorf("check brand authorization for connector %s: %w", all[i].ConnectorID, err)
				}
				if ok {
					authorized = append(authorized, &all[i])
				}
			}
			if len(authorized) > 0 {
				return only(authorized), selectedBrandAuthorization, nil
			}
		}
	}

	var defaults []*connector.Connector
	for i := range all {
		if isTenantDefault(&all[i]) {
			defaults = append(defaults, &all[i])
		}
	}
	return only(defaults), selectedTenantDefault, nil
}

// only returns the single match, or nil when there are none or several.
func only(matches []*connector.Connector) *connector.Connector {
	if len(matches) != 1 {
		return nil
	}
	return matches[0]
}

// isTenantDefault reports whether a connector was registered without a brand.
func isTenantDefault(c *connector.Connector) bool {
	b := strings.TrimSpace(c.BrandID)
	return b == "" || b == zeroBrand
}

// callerBrand is the caller's brand from the request context, or "" when the
// caller has none (an empty or zero brand routes to the tenant-wide default).
func callerBrand(ctx context.Context) string {
	b := strings.ToLower(strings.TrimSpace(brandFrom(ctx)))
	if b == zeroBrand {
		return ""
	}
	return b
}

func sameID(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

// uatVerifiable reports whether every identifier an operation's request carries
// can be checked against the UAT test-subscriber allowlist (MSISDN and ICCID).
// An activation names exactly one SIM, by ICCID; a line change names the line's
// number and SIM and, for a SIM change, the new SIM as well.
func uatVerifiable(op pc.Operation) bool {
	return op == pc.OpSubscriberGet || op == pc.OpSubscriberUsage || op == pc.OpESIMCode || op == pc.OpSIMActivate || pc.IsLineChange(op)
}

// classifyTransport maps a gateway-level failure onto the canonical taxonomy, so
// a caller sees one error vocabulary whether the fault was ours or the provider's.
func (u *usecase) classifyTransport(err error, res *invocationUC.Result) *pc.Error {
	switch {
	case errors.Is(err, invocationUC.ErrRateLimited), errors.Is(err, guardrail.ErrRateLimited):
		return pc.NewError(pc.ErrCodeRateLimited,
			"refused by the connector's own rate limit before reaching the provider", "", err.Error())
	case errors.Is(err, invocationUC.ErrConnectorInactive), errors.Is(err, invocationUC.ErrNoBaseURL),
		errors.Is(err, invocationUC.ErrInsecureBaseURL):
		return pc.NewError(pc.ErrCodeUnsupported,
			"the connection is not ready to serve traffic", "", err.Error())
	case errors.Is(err, invocationUC.ErrProviderSuspended):
		// Retryable (PROVIDER_UNAVAILABLE), and the message says nothing was
		// sent: that is what makes a retry safe for a write.
		return pc.NewError(pc.ErrCodeProviderUnavailable,
			"not attempted: provider calls are suspended by the circuit breaker or concurrency limit; nothing was sent", "", err.Error())
	case errors.Is(err, invocationUC.ErrOperationNotFound):
		return pc.NewError(pc.ErrCodeUnsupported,
			"the operation this adapter needs is not registered in the capability matrix", "", err.Error())
	case errors.Is(err, invocationUC.ErrRequestNotPrepared):
		// Configuration the provider requires is missing (for BT, the
		// operation-scoped apigw-client-id). Nothing was sent, and repeating
		// the call cannot succeed until the connection is configured.
		return pc.NewError(pc.ErrCodeUnsupported,
			"not attempted: the connection lacks configuration this operation requires; nothing was sent", "", err.Error())
	case errors.Is(err, invocationUC.ErrIdempotencyStoreRequired):
		// The deployment cannot track this write's key. Nothing was sent.
		return pc.NewError(pc.ErrCodeUnsupported,
			"not attempted: this operation requires a tracked idempotency key, and the gateway cannot track one; nothing was sent", "", err.Error())
	case errors.Is(err, invocationUC.ErrIdempotencyOutcomeUnknown):
		// An earlier request with this key was interrupted after claiming it and
		// may have reached the provider. Not retryable: the provider's state is
		// queried instead (INT-API-016).
		return pc.NewError(pc.ErrCodeOutcomeUnknown,
			"an earlier request with this idempotency key was interrupted; its outcome is unknown and it will not be sent again", "", err.Error())
	case errors.Is(err, invocationUC.ErrIdempotencyInProgress):
		// An earlier request with this key is still running and may reach the
		// provider. Nothing was sent now. Not retryable under a new key: the
		// same key answers with the first request's result once it settles.
		return pc.NewError(pc.ErrCodeOutcomeUnknown,
			"an earlier request with this idempotency key is still in progress and may reach the provider; nothing was sent now. Repeat with the same key later, never under a new one", "", err.Error())
	case errors.Is(err, invocationUC.ErrUnsupportedAuth):
		return pc.NewError(pc.ErrCodeUnsupported,
			"the connector's authentication method is not yet supported by the gateway", "", err.Error())
	case errors.Is(err, capability.ErrNotCertified), errors.Is(err, capability.ErrOperationRevoked):
		return pc.NewError(pc.ErrCodeUnsupported,
			"the operation is not invocable on this connection", "", err.Error())
	case errors.Is(err, guardrail.ErrNotATestSubscriber), errors.Is(err, guardrail.ErrNoSubscriberInCall),
		errors.Is(err, invocationUC.ErrUATUnreadableRequest):
		// Refused by the UAT test-subscriber guardrail before anything was sent.
		// Not a provider outage, and repeating the same request cannot succeed.
		return pc.NewError(pc.ErrCodeInvalidRequest,
			"refused before dispatch: the connection is in UAT and the request does not target a registered test subscriber", "", err.Error())
	case errors.Is(err, invocationUC.ErrUATUnverifiableOperation):
		// Normally refused earlier by resolveConnector; this keeps the answer the
		// same if the invocation layer is the one that catches it.
		return pc.NewError(pc.ErrCodeUnsupported,
			"the operation is not permitted while the connection is in UAT", "", err.Error())
	case errors.Is(err, invocationUC.ErrSIMChangeDenied), errors.Is(err, invocationUC.ErrCancellationDenied),
		errors.Is(err, invocationUC.ErrManualChangeOpen):
		// The line is locked, or someone's change by hand is not settled yet.
		return pc.NewError(pc.ErrCodeDeclined, "nothing was sent: "+err.Error(), "", "")
	case errors.Is(err, invocationUC.ErrSIMChangeUnverifiable), errors.Is(err, invocationUC.ErrCancellationUnverifiable):
		return pc.NewError(pc.ErrCodeInvalidRequest, "nothing was sent: "+err.Error(), "", "")
	case errors.Is(err, invocationUC.ErrSIMChangeCheckUnavailable), errors.Is(err, invocationUC.ErrCancellationCheckUnavailable),
		errors.Is(err, invocationUC.ErrSIMChangeAlertUnavailable):
		return pc.NewError(pc.ErrCodeProviderUnavailable, "not attempted: the line's locks could not be checked or its customer alerted; nothing was sent", "", err.Error())
	case errors.Is(err, invocationUC.ErrGuardrailMisconfigured):
		return pc.NewError(pc.ErrCodeUnsupported,
			"the connection's guardrails are not configured, so it cannot serve traffic", "", err.Error())
	default:
		return pc.NewError(pc.ErrCodeProviderUnavailable,
			fmt.Sprintf("provider call failed after %d attempt(s)", res.Attempts), "", err.Error())
	}
}
