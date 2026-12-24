package providergateway

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// FIXED_BROADBAND through the gateway (issue #69, stage 2).
//
// No broadband adapter exists yet, so a stub stands in for one. Properties:
//   - A broadband read resolves a FIXED_BROADBAND connector, never an MVNE one,
//     and reaches the invocation layer.
//   - Writes, and qualification, whose side effect is unconfirmed, are refused
//     before any connector is resolved or credential touched.
//   - A SANDBOX connector is never resolved for broadband. UAT on production is
//     an MVNE provisioning arrangement only.

type stubBroadbandAdapter struct {
	built     []pc.Operation
	canonical []any
	// An order answer echoes the submitted order reference, as a conforming
	// provider's does, unless echoOverride replaces it with echo.
	echoOverride bool
	echo         string
}

func (s *stubBroadbandAdapter) Provider() string          { return "stub-wholesale" }
func (s *stubBroadbandAdapter) Capability() pc.Capability { return pc.CapabilityFixedBroadband }
func (s *stubBroadbandAdapter) APIVersion() string        { return "stub-v1" }
func (s *stubBroadbandAdapter) Operations() []pc.Operation {
	return pc.BroadbandOperations()
}

func (s *stubBroadbandAdapter) Build(_ context.Context, op pc.Operation, canonical any) (*pc.ProviderCall, error) {
	s.built = append(s.built, op)
	s.canonical = append(s.canonical, canonical)
	return &pc.ProviderCall{OperationName: "stub." + string(op)}, nil
}

func (s *stubBroadbandAdapter) Parse(_ context.Context, op pc.Operation, _ int, _ []byte) (any, error) {
	switch op {
	case pc.OpBroadbandAddressSearch:
		return &pc.AddressSearchResponse{}, nil
	case pc.OpBroadbandLineAvailability:
		return &pc.LineAvailabilityResponse{}, nil
	case pc.OpBroadbandAppointmentSearch:
		return &pc.AppointmentSearchResponse{}, nil
	case pc.OpBroadbandAddressRegister:
		return &pc.AddressRegisterResponse{}, nil
	case pc.OpBroadbandAppointmentBook:
		return &pc.AppointmentBookingResult{}, nil
	case pc.OpBroadbandOrderSubmit:
		ref := s.echo
		if !s.echoOverride && len(s.canonical) > 0 {
			if sub, ok := s.canonical[len(s.canonical)-1].(*pc.OrderSubmission); ok && sub.Request != nil {
				ref = sub.Request.OrderReference
			}
		}
		return &pc.OrderSubmitResponse{OrderReference: ref, ProviderOrderReference: "PRV-1",
			State: pc.OrderAcknowledged, Accepted: true}, nil
	}
	return nil, pc.NewError(pc.ErrCodeUnsupported, "stub", "", "")
}

func broadbandConnector(id, status, uatMode string) connector.Connector {
	return connector.Connector{
		ConnectorID:   id,
		TenantID:      tenantA,
		ConnectorName: "wholesale-" + id,
		ConnectorType: string(pc.CapabilityFixedBroadband),
		ProviderName:  "stub-wholesale",
		Status:        status,
		UATMode:       uatMode,
	}
}

type bbHarness struct {
	u       *usecase
	conns   *fakeConnectors
	invoker *fakeInvoker
	adapter *stubBroadbandAdapter
}

func newBBHarness(t *testing.T, rows ...connector.Connector) *bbHarness {
	return newBBHarnessWith(t, nil, rows...)
}

func newBBHarnessWith(t *testing.T, opts []Option, rows ...connector.Connector) *bbHarness {
	t.Helper()
	h := &bbHarness{
		conns:   &fakeConnectors{rows: rows},
		invoker: &fakeInvoker{result: providerOK(`{}`)},
		adapter: &stubBroadbandAdapter{},
	}
	registry := pc.NewRegistry()
	if err := registry.Register(h.adapter); err != nil {
		t.Fatalf("register stub: %v", err)
	}
	h.u = NewUsecase(h.conns, registry, h.invoker, slog.New(slog.NewTextHandler(io.Discard, nil)), opts...).(*usecase)
	return h
}

func TestBroadbandReadsDispatchToTheFixedBroadbandConnector(t *testing.T) {
	reads := map[pc.Operation]any{
		pc.OpBroadbandAddressSearch:     &pc.AddressSearchRequest{Postcode: "ZZ1 1ZZ"},
		pc.OpBroadbandLineAvailability:  &pc.LineAvailabilityRequest{},
		pc.OpBroadbandAppointmentSearch: &pc.AppointmentSearchRequest{},
	}
	for op, req := range reads {
		h := newBBHarness(t,
			broadbandConnector("bb-1", connector.StatusActive, ""),
			nexusConnector("nx-1", tenantA, connector.StatusActive, ""))
		result, err := h.u.dispatch(ctxFor(tenantA), op, req, nil)
		if err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		if h.conns.lastType != string(pc.CapabilityFixedBroadband) || h.conns.lastStatus != connector.StatusActive {
			t.Errorf("%s resolved type=%q status=%q, want FIXED_BROADBAND/ACTIVE", op, h.conns.lastType, h.conns.lastStatus)
		}
		if len(h.invoker.gotRequests) != 1 {
			t.Fatalf("%s: %d invocations, want 1", op, len(h.invoker.gotRequests))
		}
		got := h.invoker.gotRequests[0]
		if got.ConnectorID != "bb-1" || got.Operation != "stub."+string(op) {
			t.Errorf("%s invoked %+v, want connector bb-1", op, got)
		}
		if got.IdempotencyKey != "" {
			t.Errorf("%s is a read and must not carry an idempotency key", op)
		}
		if result.Provider != "stub-wholesale" || result.ContractVersion != pc.ContractVersion {
			t.Errorf("%s provenance = %+v", op, result)
		}
	}
}

func TestBroadbandWritesAndQualificationAreNotExposed(t *testing.T) {
	blocked := []pc.Operation{
		pc.OpBroadbandAddressRegister,
		pc.OpBroadbandAppointmentBook,
		pc.OpBroadbandOrderSubmit,
		pc.OpBroadbandOfferingQualify,
	}
	for _, op := range blocked {
		h := newBBHarness(t, broadbandConnector("bb-1", connector.StatusActive, ""))
		_, err := h.u.dispatch(ctxFor(tenantA), op, struct{}{}, nil)
		assertCode(t, err, pc.ErrCodeUnsupported)
		if h.conns.lastType != "" {
			t.Errorf("%s resolved a connector before being refused", op)
		}
		if len(h.adapter.built) != 0 || len(h.invoker.gotRequests) != 0 {
			t.Errorf("%s reached the adapter or the invocation layer", op)
		}
	}
}

func TestBroadbandNeverResolvesASandboxConnector(t *testing.T) {
	h := newBBHarness(t,
		broadbandConnector("bb-uat", connector.StatusSandbox, guardrail.UATProductionTestSubscribers))
	_, err := h.u.dispatch(ctxFor(tenantA), pc.OpBroadbandAddressSearch, &pc.AddressSearchRequest{Postcode: "ZZ1 1ZZ"}, nil)
	assertCode(t, err, pc.ErrCodeUnsupported)
	if len(h.invoker.gotRequests) != 0 {
		t.Error("a sandbox broadband connector served a read")
	}
}

// A tenant with only an MVNE connection has no broadband provider, and one
// with only a broadband connection has no MVNE provider. The capabilities do
// not stand in for each other.
func TestBroadbandAndProvisioningConnectorsDoNotCrossServe(t *testing.T) {
	h := newBBHarness(t, nexusConnector("nx-1", tenantA, connector.StatusActive, ""))
	_, err := h.u.dispatch(ctxFor(tenantA), pc.OpBroadbandAddressSearch, &pc.AddressSearchRequest{Postcode: "ZZ1 1ZZ"}, nil)
	assertCode(t, err, pc.ErrCodeUnsupported)

	h = newBBHarness(t, broadbandConnector("bb-1", connector.StatusActive, ""))
	_, err = h.u.dispatch(ctxFor(tenantA), pc.OpSubscriberGet, subscriberReq(), nil)
	assertCode(t, err, pc.ErrCodeUnsupported)
	if len(h.invoker.gotRequests) != 0 {
		t.Error("a broadband connector served a provisioning read")
	}
}

// Brand routing applies to broadband exactly as to every other capability.
func TestTwoBroadbandProvidersWithoutRoutingAreAmbiguous(t *testing.T) {
	a := broadbandConnector("bb-1", connector.StatusActive, "")
	b := broadbandConnector("bb-2", connector.StatusActive, "")
	h := newBBHarness(t, a, b)
	_, err := h.u.dispatch(ctxFor(tenantA), pc.OpBroadbandLineAvailability, &pc.LineAvailabilityRequest{}, nil)
	assertCode(t, err, pc.ErrCodeUnsupported)
	if len(h.invoker.gotRequests) != 0 {
		t.Error("an ambiguous broadband provider was guessed")
	}
}
