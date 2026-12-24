package providergateway

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
)

// FIXED_BROADBAND writes through the gateway (issue #69, stage 3).
//
// Properties:
//   - Writes are refused unless the gateway is built WithBroadbandWrites. That
//     is the default, and cmd/server does not enable them.
//   - Qualification is refused even with writes enabled.
//   - An order is refused before any connector is resolved when no contact
//     resolver is configured, when the contact cannot be resolved, or when the
//     resolved contact lacks a field.
//   - The resolved contact reaches the adapter in-process, as an
//     OrderSubmission, and nowhere else.

type stubContacts struct {
	contact pc.SiteContact
	err     error
	asked   []string
}

func (s *stubContacts) ResolveSiteContact(_ context.Context, ref string) (pc.SiteContact, error) {
	s.asked = append(s.asked, ref)
	return s.contact, s.err
}

var bbContact = pc.SiteContact{GivenName: "Zelda", FamilyName: "Quixote", Email: "zelda.quixote@example.invalid"}

func bbOrder() *pc.OrderSubmitRequest {
	return &pc.OrderSubmitRequest{
		IdempotencyKey: "idem-1", OrderReference: "ZN-1", ProductOfferingRef: "offer",
		BillingReference: "billing", SiteAddress: pc.SiteAddressRef{SiteAddressID: "R1"},
		OpenreachAddress:   pc.OpenreachAddressRef{NADID: "A1", DistrictCode: "ZZ"},
		CustomerContactRef: "contact-ref-1", AccessTechnology: pc.AccessSOGEA, LineType: pc.LineNew,
		EndUserType: pc.EndUserResidential, ContractTerm: pc.ContractTerm{Length: 1, Unit: pc.TermMonth},
	}
}

func bbRegistration() *pc.AddressRegisterRequest {
	return &pc.AddressRegisterRequest{IdempotencyKey: "idem-2", Address: pc.PostalAddress{
		BuildingNumber: "1", StreetName: "Example Lane", PostTown: "London", Postcode: "ZZ1 1ZZ"}}
}

func bbBooking() *pc.AppointmentBookRequest {
	start := time.Date(2026, 2, 20, 8, 0, 0, 0, time.UTC)
	return &pc.AppointmentBookRequest{IdempotencyKey: "idem-3",
		OpenreachAddress: pc.OpenreachAddressRef{NADID: "A1", DistrictCode: "ZZ"},
		AccessTechnology: pc.AccessSOGEA, LineType: pc.LineNew,
		Slot: pc.AppointmentSlot{Start: start, End: start.Add(5 * time.Hour)}}
}

func TestBroadbandWritesAreOffByDefault(t *testing.T) {
	h := newBBHarness(t, broadbandConnector("bb-1", connector.StatusActive, ""))
	ctx := ctxFor(tenantA)
	_, err := h.u.RegisterAddress(ctx, bbRegistration())
	assertCode(t, err, pc.ErrCodeUnsupported)
	_, err = h.u.BookAppointment(ctx, bbBooking())
	assertCode(t, err, pc.ErrCodeUnsupported)
	_, err = h.u.SubmitOrder(ctx, bbOrder())
	assertCode(t, err, pc.ErrCodeUnsupported)
	if h.conns.lastType != "" || len(h.adapter.built) != 0 || len(h.invoker.gotRequests) != 0 {
		t.Error("a broadband write got past the guard with writes disabled")
	}
}

func TestEnabledBroadbandWritesDispatchWithTheirKeys(t *testing.T) {
	contacts := &stubContacts{contact: bbContact}
	h := newBBHarnessWith(t, []Option{WithBroadbandWrites(contacts)}, broadbandConnector("bb-1", connector.StatusActive, ""))
	ctx := ctxFor(tenantA)
	if _, err := h.u.RegisterAddress(ctx, bbRegistration()); err != nil {
		t.Fatalf("registration: %v", err)
	}
	if _, err := h.u.BookAppointment(ctx, bbBooking()); err != nil {
		t.Fatalf("booking: %v", err)
	}
	if _, err := h.u.SubmitOrder(ctx, bbOrder()); err != nil {
		t.Fatalf("order: %v", err)
	}
	want := []pc.Operation{pc.OpBroadbandAddressRegister, pc.OpBroadbandAppointmentBook, pc.OpBroadbandOrderSubmit}
	if len(h.adapter.built) != 3 {
		t.Fatalf("built = %v", h.adapter.built)
	}
	for i, op := range want {
		if h.adapter.built[i] != op {
			t.Errorf("built[%d] = %s, want %s", i, h.adapter.built[i], op)
		}
	}
	sub, ok := h.adapter.canonical[2].(*pc.OrderSubmission)
	if !ok {
		t.Fatalf("the adapter received %T for an order, want *OrderSubmission", h.adapter.canonical[2])
	}
	if sub.Contact != bbContact || sub.Request.CustomerContactRef != "contact-ref-1" {
		t.Errorf("submission = %+v", sub.Request)
	}
	if len(contacts.asked) != 1 || contacts.asked[0] != "contact-ref-1" {
		t.Errorf("resolver asked = %v", contacts.asked)
	}
}

func TestWritesWithoutAnIdempotencyKeyAreRefusedBeforeDispatch(t *testing.T) {
	h := newBBHarnessWith(t, []Option{WithBroadbandWrites(&stubContacts{contact: bbContact})}, broadbandConnector("bb-1", connector.StatusActive, ""))
	ctx := ctxFor(tenantA)
	reg := bbRegistration()
	reg.IdempotencyKey = ""
	_, err := h.u.RegisterAddress(ctx, reg)
	assertCode(t, err, pc.ErrCodeInvalidRequest)
	book := bbBooking()
	book.IdempotencyKey = ""
	_, err = h.u.BookAppointment(ctx, book)
	assertCode(t, err, pc.ErrCodeInvalidRequest)
	order := bbOrder()
	order.IdempotencyKey = ""
	_, err = h.u.SubmitOrder(ctx, order)
	assertCode(t, err, pc.ErrCodeInvalidRequest)
	if len(h.invoker.gotRequests) != 0 {
		t.Error("a keyless write was dispatched")
	}
}

func TestQualificationStaysRefusedWithWritesEnabled(t *testing.T) {
	h := newBBHarnessWith(t, []Option{WithBroadbandWrites(&stubContacts{contact: bbContact})}, broadbandConnector("bb-1", connector.StatusActive, ""))
	_, err := h.u.QualifyOffering(ctxFor(tenantA), &pc.OfferingQualifyRequest{
		OpenreachAddress: pc.OpenreachAddressRef{NADID: "A1", DistrictCode: "ZZ"}})
	assertCode(t, err, pc.ErrCodeUnsupported)
	if h.conns.lastType != "" || len(h.invoker.gotRequests) != 0 {
		t.Error("qualification got past the guard")
	}
}

// WithBroadbandWrites(nil) enables nothing: every write stays refused before
// a connector is resolved, and the misconfiguration is logged.
func TestWritesWithoutAResolverStayDisabled(t *testing.T) {
	var logs bytes.Buffer
	h := newBBHarnessWith(t, nil, broadbandConnector("bb-1", connector.StatusActive, ""))
	u := NewUsecase(h.conns, h.u.registry, h.invoker, slog.New(slog.NewTextHandler(&logs, nil)), WithBroadbandWrites(nil))
	if BroadbandWritesEnabled(u) {
		t.Fatal("WithBroadbandWrites(nil) enabled writes")
	}
	if !strings.Contains(logs.String(), "without a site contact resolver") {
		t.Errorf("the misconfiguration was not logged: %q", logs.String())
	}
	bb, _ := AsBroadband(u)
	ctx := ctxFor(tenantA)
	_, err := bb.SubmitOrder(ctx, bbOrder())
	assertCode(t, err, pc.ErrCodeUnsupported)
	_, err = bb.RegisterAddress(ctx, bbRegistration())
	assertCode(t, err, pc.ErrCodeUnsupported)
	_, err = bb.BookAppointment(ctx, bbBooking())
	assertCode(t, err, pc.ErrCodeUnsupported)
	if h.conns.lastType != "" || len(h.adapter.built) != 0 || len(h.invoker.gotRequests) != 0 {
		t.Error("a write got past a gateway with no contact resolver")
	}
}

func TestWritesAreEnabledOnlyWithAResolver(t *testing.T) {
	h := newBBHarnessWith(t, nil, broadbandConnector("bb-1", connector.StatusActive, ""))
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	if BroadbandWritesEnabled(NewUsecase(h.conns, h.u.registry, h.invoker, discard)) {
		t.Error("the default gateway enables broadband writes")
	}
	if !BroadbandWritesEnabled(NewUsecase(h.conns, h.u.registry, h.invoker, discard,
		WithBroadbandWrites(&stubContacts{contact: bbContact}))) {
		t.Error("a gateway with a resolver does not enable broadband writes")
	}
	// A later nil cannot leave writes on with no resolver.
	if BroadbandWritesEnabled(NewUsecase(h.conns, h.u.registry, h.invoker, discard,
		WithBroadbandWrites(&stubContacts{contact: bbContact}), WithBroadbandWrites(nil))) {
		t.Error("WithBroadbandWrites(nil) after a resolver left writes enabled")
	}
}

func TestOrderWithAnUnusableContactFailsClosed(t *testing.T) {
	var logs bytes.Buffer
	cases := map[string]*stubContacts{
		"resolver error":  {err: errors.New("no contact for Zelda Quixote")},
		"no given name":   {contact: pc.SiteContact{FamilyName: "Quixote", Email: "z@example.invalid"}},
		"no family name":  {contact: pc.SiteContact{GivenName: "Zelda", Email: "z@example.invalid"}},
		"no email":        {contact: pc.SiteContact{GivenName: "Zelda", FamilyName: "Quixote"}},
		"malformed email": {contact: pc.SiteContact{GivenName: "Zelda", FamilyName: "Quixote", Email: "zelda"}},
		"nothing at all":  {},
	}
	for name, contacts := range cases {
		h := newBBHarnessWith(t, []Option{WithBroadbandWrites(contacts)}, broadbandConnector("bb-1", connector.StatusActive, ""))
		h.u.logger = slog.New(slog.NewTextHandler(&logs, nil))
		_, err := h.u.SubmitOrder(ctxFor(tenantA), bbOrder())
		assertCode(t, err, pc.ErrCodeInvalidRequest)
		if strings.Contains(strings.ToLower(err.Error()), "zelda") || strings.Contains(strings.ToLower(err.Error()), "quixote") {
			t.Errorf("%s: error echoes contact data: %v", name, err)
		}
		if h.conns.lastType != "" || len(h.invoker.gotRequests) != 0 {
			t.Errorf("%s: the order got past the gateway", name)
		}
	}
	if l := strings.ToLower(logs.String()); strings.Contains(l, "zelda") || strings.Contains(l, "quixote") {
		t.Errorf("logs echo contact data:\n%s", logs.String())
	}
}

// ─── the echoed order reference ──────────────────────────────────────────────

func TestAnOrderAnswerEchoingTheReferenceIsReported(t *testing.T) {
	h := newBBHarnessWith(t, []Option{WithBroadbandWrites(&stubContacts{contact: bbContact})}, broadbandConnector("bb-1", connector.StatusActive, ""))
	req := bbOrder()
	req.OrderReference = "  ZN-1  "
	result, err := h.u.SubmitOrder(ctxFor(tenantA), req)
	if err != nil {
		t.Fatalf("order: %v", err)
	}
	resp := result.Response.(*pc.OrderSubmitResponse)
	if !resp.Accepted || resp.ProviderOrderReference != "PRV-1" || result.Replayed {
		t.Errorf("order = %+v (replayed %v)", resp, result.Replayed)
	}
}

func TestAnOrderAnswerNotEchoingTheReferenceIsAnUnknownOutcome(t *testing.T) {
	for name, echo := range map[string]string{"another reference": "ZN-2", "no reference": "", "case differs": "zn-1"} {
		h := newBBHarnessWith(t, []Option{WithBroadbandWrites(&stubContacts{contact: bbContact})}, broadbandConnector("bb-1", connector.StatusActive, ""))
		h.adapter.echoOverride, h.adapter.echo = true, echo
		result, err := h.u.SubmitOrder(ctxFor(tenantA), bbOrder())
		if result != nil {
			t.Errorf("%s: a mismatched answer was reported: %+v", name, result.Response)
		}
		assertCode(t, err, pc.ErrCodeOutcomeUnknown)
		if len(h.invoker.gotRequests) != 1 {
			t.Errorf("%s: %d invocations, want 1", name, len(h.invoker.gotRequests))
		}
	}
}

// ─── replay ──────────────────────────────────────────────────────────────────

func replayedOrderResult(outcome string, status int, orderID string) *invocationUC.Result {
	return &invocationUC.Result{InvocationID: "inv_first", Status: status, Attempts: 1, Outcome: outcome,
		OutcomeClass: "SUCCESS", ProviderTransactionID: orderID, Replayed: true}
}

func TestASuccessfulOrderReplayReturnsTheRecordedOrder(t *testing.T) {
	h := newBBHarnessWith(t, []Option{WithBroadbandWrites(&stubContacts{contact: bbContact})}, broadbandConnector("bb-1", connector.StatusActive, ""))
	h.invoker.result = replayedOrderResult("SUCCESS", 201, "PRV-7")
	// Parse is never reached: an echo mismatch here would fail the call.
	h.adapter.echoOverride, h.adapter.echo = true, "not-read"
	result, err := h.u.SubmitOrder(ctxFor(tenantA), bbOrder())
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	resp := result.Response.(*pc.OrderSubmitResponse)
	if !result.Replayed || result.InvocationID != "inv_first" || !resp.Accepted || resp.State != pc.OrderAcknowledged ||
		resp.ProviderOrderReference != "PRV-7" || resp.OrderReference != "ZN-1" || resp.RequestedCompletionDate != nil {
		t.Errorf("replay = %+v, response %+v", result, resp)
	}
}

func TestAnOrderReplayWithoutARecordedSuccessIsAnUnknownOutcome(t *testing.T) {
	cases := map[string]struct {
		res *invocationUC.Result
		err error
	}{
		"no order id":       {res: replayedOrderResult("SUCCESS", 201, "")},
		"blank order id":    {res: replayedOrderResult("SUCCESS", 201, "  ")},
		"provider rejected": {res: replayedOrderResult("PROVIDER_REJECTED", 400, ""), err: errors.New("recorded refusal")},
		"outcome unknown":   {res: replayedOrderResult("OUTCOME_UNKNOWN", 0, ""), err: errors.New("recorded timeout")},
		"recorded error":    {res: replayedOrderResult("SUCCESS", 201, "PRV-7"), err: errors.New("recorded error")},
		"non-2xx success":   {res: replayedOrderResult("SUCCESS", 500, "PRV-7")},
		"pending":           {res: replayedOrderResult("PENDING", 202, "PRV-7")},
	}
	for name, c := range cases {
		h := newBBHarnessWith(t, []Option{WithBroadbandWrites(&stubContacts{contact: bbContact})}, broadbandConnector("bb-1", connector.StatusActive, ""))
		h.invoker.result, h.invoker.err = c.res, c.err
		result, err := h.u.SubmitOrder(ctxFor(tenantA), bbOrder())
		if result != nil {
			t.Errorf("%s: replay reported %+v", name, result.Response)
		}
		var ce *pc.Error
		if !errors.As(err, &ce) || ce.Code != pc.ErrCodeOutcomeUnknown {
			t.Errorf("%s: err = %v, want OUTCOME_UNKNOWN", name, err)
		}
	}
}

// ─── registration replay ─────────────────────────────────────────────────────

func replayedRegistrationResult(outcome string, status int, siteID string) *invocationUC.Result {
	return &invocationUC.Result{InvocationID: "inv_first", Status: status, Attempts: 1, Outcome: outcome,
		OutcomeClass: "SUCCESS", ReplayReference: siteID, Replayed: true}
}

func TestASuccessfulRegistrationReplayReturnsTheRecordedSiteAddress(t *testing.T) {
	h := newBBHarnessWith(t, []Option{WithBroadbandWrites(&stubContacts{contact: bbContact})}, broadbandConnector("bb-1", connector.StatusActive, ""))
	h.invoker.result = replayedRegistrationResult("SUCCESS", 201, "R-7")
	result, err := h.u.RegisterAddress(ctxFor(tenantA), bbRegistration())
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	resp := result.Response.(*pc.AddressRegisterResponse)
	if !result.Replayed || result.InvocationID != "inv_first" || resp.SiteAddress.SiteAddressID != "R-7" || resp.Address != (pc.PostalAddress{}) {
		t.Errorf("replay = %+v, response %+v", result, resp)
	}
}

func TestARegistrationReplayWithoutARecordedSiteAddressIsAnUnknownOutcome(t *testing.T) {
	withTxn := replayedRegistrationResult("SUCCESS", 201, "")
	// A transaction id is never taken for a site address.
	withTxn.ProviderTransactionID = "R-7"
	cases := map[string]struct {
		res *invocationUC.Result
		err error
	}{
		"no site address":       {res: replayedRegistrationResult("SUCCESS", 201, "")},
		"blank site address":    {res: replayedRegistrationResult("SUCCESS", 201, "  ")},
		"only a transaction id": {res: withTxn},
		"provider rejected":     {res: replayedRegistrationResult("PROVIDER_REJECTED", 400, ""), err: errors.New("recorded refusal")},
		"outcome unknown":       {res: replayedRegistrationResult("OUTCOME_UNKNOWN", 0, ""), err: errors.New("recorded timeout")},
		"recorded error":        {res: replayedRegistrationResult("SUCCESS", 201, "R-7"), err: errors.New("recorded error")},
		"non-2xx success":       {res: replayedRegistrationResult("SUCCESS", 503, "R-7")},
		"pending":               {res: replayedRegistrationResult("PENDING", 202, "R-7")},
	}
	for name, c := range cases {
		h := newBBHarnessWith(t, []Option{WithBroadbandWrites(&stubContacts{contact: bbContact})}, broadbandConnector("bb-1", connector.StatusActive, ""))
		h.invoker.result, h.invoker.err = c.res, c.err
		result, err := h.u.RegisterAddress(ctxFor(tenantA), bbRegistration())
		if result != nil {
			t.Errorf("%s: replay reported %+v", name, result.Response)
		}
		var ce *pc.Error
		if !errors.As(err, &ce) || ce.Code != pc.ErrCodeOutcomeUnknown {
			t.Errorf("%s: err = %v, want OUTCOME_UNKNOWN", name, err)
		}
	}
}

// A replay reference answers only the registration it was recorded for: an
// order replay never reads it.
func TestAnOrderReplayIgnoresAReplayReference(t *testing.T) {
	h := newBBHarnessWith(t, []Option{WithBroadbandWrites(&stubContacts{contact: bbContact})}, broadbandConnector("bb-1", connector.StatusActive, ""))
	h.invoker.result = replayedRegistrationResult("SUCCESS", 201, "R-7")
	if _, err := h.u.SubmitOrder(ctxFor(tenantA), bbOrder()); err == nil {
		t.Fatal("an order replay with only a replay reference was reported accepted")
	}
}
