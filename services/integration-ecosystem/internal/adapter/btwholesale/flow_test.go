package btwholesale_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	bt "zoikonex/integration-ecosystem/internal/adapter/btwholesale"
	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	dominv "zoikonex/integration-ecosystem/internal/domain/invocation"
	dommap "zoikonex/integration-ecosystem/internal/domain/mapping"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/repository/oauth2cc"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	dlqUC "zoikonex/integration-ecosystem/internal/usecase/dlq"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
	gw "zoikonex/integration-ecosystem/internal/usecase/providergateway"
)

// End to end against a mock BT Wholesale: the real OAuth2 client-credentials
// token source, the real invocation gateway (ledger, idempotency keys, retry,
// DLQ) and the real canonical gateway, with this adapter registered as it is
// in cmd/server. Only storage is faked.
//
// All identifiers and contact values are synthetic. No value from the BT
// documents is used.

const (
	tenantA = "11111111-1111-1111-1111-111111111111"
	tenantB = "22222222-2222-2222-2222-222222222222"

	testClientID     = "test-client-id"
	testClientSecret = "test-client-secret"
	testGatewayID    = "test-apigw-client-id"
	testToken        = "test-bearer-token"
)

// ─── mock BT ─────────────────────────────────────────────────────────────────

type seen struct {
	Method, Path string
	Query        map[string]string
	Header       http.Header
	Body         []byte
}

type mockBT struct {
	srv        *httptest.Server
	mu         sync.Mutex
	requests   []seen
	tokenCalls atomic.Int32
	// failWith answers a path with this status and body instead of the sample.
	failWith map[string]struct {
		status int
		body   string
	}
	// delay holds a route's answer back, after the request was received.
	delay map[string]time.Duration
	// cut answers a route with its status and only this many bytes of its
	// body, then drops the connection.
	cut map[string]int
}

var samples = map[string]struct {
	status int
	body   string
}{
	"GET /common/geographicAddressManagement/v1/geographicAddress": {200,
		`[{"id":"A00000000001","streetNr":"1","streetName":"Example Lane","postcode":"AB1 2CD","city":"London","country":"UK"}]`},
	"GET /v1/line-availability/line": {200,
		`{"lineAvailability":[{"technology":"FTTC","available":true},{"technology":"SOGEA","available":true},{"technology":"ADSL","available":false}]}`},
	"POST /common/geographicAddressManagement/v1/geographicAddress": {201,
		`{"id":"R00000000001","streetNr":"1","streetName":"Example Lane","postcode":"AB1 2CD","city":"London","country":"UK"}`},
	"POST /hubco/tmf/productOfferingQualification/v4/productOfferingQualification": {200,
		`{"id":"POQ-1","state":"done","productOfferingQualificationItem":[{"id":"1","state":"approved","eligibilityUnavailabilityReason":[]}]}`},
	"POST /common/appointmentManagement/v4/searchTimeSlot": {200,
		`{"availableTimeSlot":[{"id":"TS001","validFor":{"startDateTime":"2026-02-20T08:00:00Z","endDateTime":"2026-02-20T13:00:00Z"}}]}`},
	"POST /common/appointmentManagement/v4/appointment": {201,
		`{"id":"APPT-1","BESAppointmentId":"APPT-1","state":"confirmed","validFor":{"startDateTime":"2026-02-20T08:00:00Z","endDateTime":"2026-02-20T13:00:00Z"}}`},
	"POST /hubco/tmf/productOrderingManagement/v4/productOrder": {201,
		`{"id":"BT-ORD-1","externalId":"ZN-ORDER-1","state":"acknowledged","requestedCompletionDate":"2026-02-20T08:00:00Z"}`},
}

func newMockBT(t *testing.T) *mockBT {
	m := &mockBT{failWith: map[string]struct {
		status int
		body   string
	}{}}
	m.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/oauth/accesstoken" {
			m.tokenCalls.Add(1)
			// API 1 as the DOCX documents it: Basic auth, form body, snake_case.
			id, secret, ok := r.BasicAuth()
			if r.Method != http.MethodPost || !ok || id != testClientID || secret != testClientSecret ||
				!strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") ||
				!strings.Contains(string(body), "grant_type=client_credentials") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"access_token":"`+testToken+`","token_type":"Bearer","expires_in":3599}`)
			return
		}
		q := map[string]string{}
		for k, v := range r.URL.Query() {
			q[k] = v[0]
		}
		m.mu.Lock()
		m.requests = append(m.requests, seen{Method: r.Method, Path: r.URL.Path, Query: q, Header: r.Header.Clone(), Body: body})
		fail, failing := m.failWith[r.Method+" "+r.URL.Path]
		wait := m.delay[r.Method+" "+r.URL.Path]
		cutAt, cutting := m.cut[r.Method+" "+r.URL.Path]
		m.mu.Unlock()
		if wait > 0 {
			time.Sleep(wait)
		}

		if r.Header.Get("Authorization") != "Bearer "+testToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		answer, ok := samples[r.Method+" "+r.URL.Path]
		if failing {
			answer, ok = fail, true
		}
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if cutting {
			// The full length is promised and only part of it is sent.
			w.Header().Set("Content-Length", fmt.Sprint(len(answer.body)))
			w.WriteHeader(answer.status)
			_, _ = io.WriteString(w, answer.body[:cutAt])
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(answer.status)
		_, _ = io.WriteString(w, answer.body)
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockBT) fail(route string, status int, body string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failWith[route] = struct {
		status int
		body   string
	}{status, body}
}

func (m *mockBT) slow(route string, d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.delay == nil {
		m.delay = map[string]time.Duration{}
	}
	m.delay[route] = d
}

func (m *mockBT) cutAfter(route string, n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cut == nil {
		m.cut = map[string]int{}
	}
	m.cut[route] = n
}

func (m *mockBT) calls(route string) []seen {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []seen
	for _, s := range m.requests {
		if s.Method+" "+s.Path == route {
			out = append(out, s)
		}
	}
	return out
}

func (m *mockBT) all() []seen {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]seen(nil), m.requests...)
}

// ─── fakes for storage ───────────────────────────────────────────────────────

type connectors struct{ rows []connector.Connector }

func (c *connectors) Create(context.Context, *connector.Connector) error { return nil }
func (c *connectors) Update(context.Context, *connector.Connector) error { return nil }

// GetByID is tenant-scoped, as the postgres repository is.
func (c *connectors) GetByID(ctx context.Context, id string) (*connector.Connector, error) {
	for i := range c.rows {
		if c.rows[i].ConnectorID == id && c.rows[i].TenantID == postgres.GetTenantID(ctx) {
			row := c.rows[i]
			return &row, nil
		}
	}
	return nil, nil
}

func (c *connectors) ListByTenant(_ context.Context, tenant, kind, status string) ([]connector.Connector, error) {
	var out []connector.Connector
	for _, r := range c.rows {
		if r.TenantID == tenant && r.ConnectorType == kind && r.Status == status {
			out = append(out, r)
		}
	}
	return out, nil
}

// operations is each connector's capability matrix, seeded from the catalogue
// exactly as POST /v1/connectors/{id}/operations/seed does.
type operations struct {
	rows map[string]capability.Operation
}

func seedMatrix(connectorIDs ...string) *operations {
	o := &operations{rows: map[string]capability.Operation{}}
	for _, id := range connectorIDs {
		for _, e := range bt.Catalog() {
			o.rows[id+"|"+e.Name] = capability.Operation{
				OperationID: id + "-" + e.Name, ConnectorID: id, OperationName: e.Name,
				HTTPMethod: e.Method, PathTemplate: e.Path,
				// A careless operator marking every row retryable must not make
				// a write retryable.
				IsRetryable:         true,
				CertificationStatus: capability.CertCertified,
			}
		}
	}
	return o
}

func (o *operations) GetByName(_ context.Context, connectorID, name string) (*capability.Operation, error) {
	if r, ok := o.rows[connectorID+"|"+name]; ok {
		return &r, nil
	}
	return nil, nil
}
func (o *operations) Create(context.Context, *capability.Operation) error { return nil }
func (o *operations) GetByID(context.Context, string) (*capability.Operation, error) {
	return nil, nil
}
func (o *operations) ListByConnector(context.Context, string) ([]capability.Operation, error) {
	return nil, nil
}
func (o *operations) Update(context.Context, *capability.Operation) error { return nil }
func (o *operations) Delete(context.Context, string) error                { return nil }

type ledger struct {
	mu   sync.Mutex
	rows []dominv.Record
}

func (l *ledger) Create(_ context.Context, r *dominv.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rows = append(l.rows, *r)
	return nil
}
func (l *ledger) List(context.Context, string, int) ([]dominv.Record, error) { return nil, nil }

type creds struct {
	byPath map[string]*domcred.Credential
}

func (c *creds) Resolve(_ context.Context, path string) (*domcred.Credential, error) {
	if cr, ok := c.byPath[path]; ok {
		cp := *cr
		return &cp, nil
	}
	return nil, domcred.ErrNotFound
}
func (c *creds) Name() string { return "test" }

type dlq struct {
	dlqUC.DLQUsecase
	mu    sync.Mutex
	items []dlqUC.EnqueueRequest
}

func (d *dlq) EnqueueRecord(_ context.Context, r dlqUC.EnqueueRequest) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.items = append(d.items, r)
	return nil
}

type keys struct {
	mu     sync.Mutex
	claims map[string]*dominv.KeyClaim
}

func (k *keys) Claim(_ context.Context, connectorID, key, fingerprint string) (*dominv.KeyClaim, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if c, ok := k.claims[connectorID+"|"+key]; ok {
		cp := *c
		return &cp, nil
	}
	k.claims[connectorID+"|"+key] = &dominv.KeyClaim{Fingerprint: fingerprint, State: dominv.KeyInFlight}
	return nil, nil
}

func (k *keys) Complete(_ context.Context, connectorID, key, invocationID string, result []byte, errMsg string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	c := k.claims[connectorID+"|"+key]
	c.State, c.InvocationID, c.ResultJSON, c.ErrorMessage = dominv.KeyCompleted, invocationID, result, errMsg
	return nil
}

func (k *keys) Release(_ context.Context, connectorID, key string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.claims, connectorID+"|"+key)
	return nil
}

type mappings struct{ entries map[string]string }

func (m *mappings) ResolveForward(_ context.Context, connectorID string, kind dommap.Kind, canonical string) (string, error) {
	if v, ok := m.entries[connectorID+"|"+string(kind)+"|"+canonical]; ok {
		return v, nil
	}
	return "", dommap.ErrNoMapping
}

// connectorMappings registers a connector's BT settings. cug distinguishes
// tenants' configurations.
func (m *mappings) register(connectorID, cug string) {
	set := func(kind dommap.Kind, canonical, value string) {
		m.entries[connectorID+"|"+string(kind)+"|"+canonical] = value
	}
	set(dommap.KindPlan, "zoiko-fibre-80", "OFFER-MAIN")
	set(dommap.KindPlan, "zoiko-fibre-family", "FAMILY-1")
	set(dommap.KindFeature, "router", "ADDON-ROUTER")
	set(dommap.KindBillingCode, "zoiko-billing-1", "BILLACCT-1")
	set(dommap.KindBillingCode, "bt.cug_id", cug)
	set(dommap.KindBillingCode, "bt.reseller_id", "RESELLER-TEST")
	set(dommap.KindBillingCode, "bt.appointment_product_family", "FAMILY-HDR")
	set(dommap.KindBillingCode, "bt.appointment_product_specification", "SPEC-1")
	set(dommap.KindBillingCode, "bt.install_type.existing", "INSTALL-E")
	set(dommap.KindBillingCode, "bt.install_type.new", "INSTALL-N")
}

type contacts struct {
	byRef map[string]pc.SiteContact
	err   error
	calls atomic.Int32
}

func (c *contacts) ResolveSiteContact(_ context.Context, ref string) (pc.SiteContact, error) {
	c.calls.Add(1)
	if c.err != nil {
		return pc.SiteContact{}, c.err
	}
	return c.byRef[ref], nil
}

// matches records the order ids the invocation gateway asked to correlate
// with stored notifications (Options.Completions).
type matches struct {
	mu  sync.Mutex
	ids []string
}

func (m *matches) MatchPending(_ context.Context, _, _, providerTransactionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ids = append(m.ids, providerTransactionID)
	return nil
}

func (m *matches) seen() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.ids...)
}

// ─── harness ─────────────────────────────────────────────────────────────────

type harness struct {
	bt       *mockBT
	matches  *matches
	conns    *connectors
	ledger   *ledger
	dlq      *dlq
	keys     *keys
	creds    *creds
	maps     *mappings
	contacts *contacts
	ops      *operations
	invoker  invocationUC.Usecase
	gateway  gw.Broadband
	logs     *bytes.Buffer
}

type option func(*setup)

type setup struct {
	writes      bool
	noResolver  bool
	clientIDSet bool
	noKeyStore  bool
	uncertified bool
}

func withoutWrites() option   { return func(s *setup) { s.writes = false } }
func withoutResolver() option { return func(s *setup) { s.noResolver = true } }
func withoutClientID() option { return func(s *setup) { s.clientIDSet = false } }

// withoutKeyStore builds the invocation gateway with no idempotency key store.
func withoutKeyStore() option { return func(s *setup) { s.noKeyStore = true } }

// uncertifiedMatrix seeds every operation UNCERTIFIED. The harness never
// requires certification, as with REQUIRE_CONNECTOR_CERTIFICATION=false.
func uncertifiedMatrix() option { return func(s *setup) { s.uncertified = true } }

func btConnector(id, tenant, baseURL string) connector.Connector {
	return connector.Connector{
		ConnectorID: id, TenantID: tenant, ConnectorName: "BT Wholesale " + id,
		ConnectorType: string(pc.CapabilityFixedBroadband), ProviderName: " BT-Wholesale ",
		Status: connector.StatusActive, BaseURL: baseURL, AuthType: "OAUTH2_CLIENT_CREDENTIALS",
		VaultCredentialPath: "vault/" + id,
		// Three attempts are allowed; only reads may use them.
		RetryPolicy: &connector.RetryPolicy{MaxAttempts: 3, BackoffType: "FIXED"},
	}
}

func newHarness(t *testing.T, opts ...option) *harness {
	t.Helper()
	s := &setup{writes: true, clientIDSet: true}
	for _, o := range opts {
		o(s)
	}
	m := newMockBT(t)
	h := &harness{
		bt:     m,
		conns:  &connectors{rows: []connector.Connector{btConnector("bt-a", tenantA, m.srv.URL), btConnector("bt-b", tenantB, m.srv.URL)}},
		ledger: &ledger{}, dlq: &dlq{}, keys: &keys{claims: map[string]*dominv.KeyClaim{}},
		maps:     &mappings{entries: map[string]string{}},
		contacts: &contacts{byRef: map[string]pc.SiteContact{"contact-ref-1": siteContact}},
		logs:     &bytes.Buffer{},
		matches:  &matches{},
	}
	h.maps.register("bt-a", "CUG-TENANT-A")
	h.maps.register("bt-b", "CUG-TENANT-B")
	h.creds = &creds{byPath: map[string]*domcred.Credential{}}
	for _, id := range []string{"bt-a", "bt-b"} {
		c := &domcred.Credential{ClientID: testClientID, ClientSecret: testClientSecret, TokenURL: m.srv.URL + "/oauth/accesstoken"}
		if s.clientIDSet {
			// As onboarding stores it: under "value", named apigw-client-id.
			c.Value, c.ValueKey, c.HeaderName = testGatewayID, domcred.ValueKeyCanonical, "apigw-client-id"
		}
		h.creds.byPath["vault/"+id] = c
	}

	logger := slog.New(slog.NewJSONHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	tokens := oauth2cc.NewTokenProvider(h.creds, m.srv.Client(), logger, oauth2cc.Options{})
	interp := bt.NewInterpreter()
	var n atomic.Int64
	h.ops = seedMatrix("bt-a", "bt-b")
	if s.uncertified {
		for k, r := range h.ops.rows {
			r.CertificationStatus = capability.CertUncertified
			h.ops.rows[k] = r
		}
	}
	var keyStore dominv.KeyStore = h.keys
	if s.noKeyStore {
		keyStore = nil
	}
	h.invoker = invocationUC.NewUsecase(h.conns, h.ops, h.ledger, h.creds, h.dlq,
		invocationUC.NewRateLimiter(), m.srv.Client(), logger,
		invocationUC.Options{
			DefaultTimeout: 5 * time.Second,
			MaxAttempts:    3,
			Interpreters:   map[string]invocationUC.ResponseInterpreter{bt.ProviderName: interp},
			Decorators:     map[string]invocationUC.RequestDecorator{bt.ProviderName: interp},
			// As cmd/server registers it.
			CapabilityPolicies: map[string]invocationUC.DispatchPolicy{string(pc.CapabilityFixedBroadband): bt.BroadbandPolicy{}},
			OAuth2Tokens:       oauth2cc.GatewayTokens{Provider: tokens},
			Keys:               keyStore,
			Completions:        h.matches,
		},
		func() string { return fmt.Sprintf("inv-%d", n.Add(1)) })

	registry := pc.NewRegistry()
	if err := registry.Register(bt.New(h.maps)); err != nil {
		t.Fatal(err)
	}
	var gopts []gw.Option
	if s.writes {
		var resolver pc.SiteContactResolver = h.contacts
		if s.noResolver {
			resolver = nil
		}
		gopts = append(gopts, gw.WithBroadbandWrites(resolver))
	}
	g, ok := gw.AsBroadband(gw.NewUsecase(h.conns, registry, h.invoker, logger, gopts...))
	if !ok {
		t.Fatal("gateway does not implement the broadband port")
	}
	h.gateway = g
	return h
}

func ctxFor(tenant string) context.Context {
	return context.WithValue(context.Background(), postgres.TenantIDKey, tenant)
}

var siteContact = pc.SiteContact{GivenName: "Zelda", FamilyName: "Quixote", Email: "zelda.quixote@example.invalid"}

// piiPattern finds the contact anywhere it must not be.
var piiPattern = regexp.MustCompile(`(?i)zelda|quixote|example\.invalid`)

func t0(s string) time.Time {
	v, _ := time.Parse(time.RFC3339, s)
	return v
}

func openreach() pc.OpenreachAddressRef {
	return pc.OpenreachAddressRef{NADID: "A00000000001", DistrictCode: "ZZ"}
}

func orderRequest(key string) *pc.OrderSubmitRequest {
	return &pc.OrderSubmitRequest{
		IdempotencyKey: key, OrderReference: "ZN-ORDER-1",
		ProductOfferingRef: "zoiko-fibre-80", AddOnOfferingRefs: []string{"router"},
		BillingReference:   "zoiko-billing-1",
		SiteAddress:        pc.SiteAddressRef{SiteAddressID: "R00000000001"},
		OpenreachAddress:   openreach(),
		Appointment:        &pc.AppointmentRef{AppointmentID: "APPT-1", Start: t0("2026-02-20T08:00:00Z")},
		CustomerContactRef: "contact-ref-1",
		AccessTechnology:   pc.AccessSOGEA, LineType: pc.LineExisting,
		EndUserType: pc.EndUserResidential, ContractTerm: pc.ContractTerm{Length: 1, Unit: pc.TermMonth},
	}
}

func canonicalCode(t *testing.T, err error) pc.ErrorCode {
	t.Helper()
	var ce *pc.Error
	if !errors.As(err, &ce) {
		t.Fatalf("not a canonical error: %v (%T)", err, err)
	}
	return ce.Code
}

const (
	routeSearch      = "GET /common/geographicAddressManagement/v1/geographicAddress"
	routeLine        = "GET /v1/line-availability/line"
	routeRegister    = "POST /common/geographicAddressManagement/v1/geographicAddress"
	routePOQ         = "POST /hubco/tmf/productOfferingQualification/v4/productOfferingQualification"
	routeApptSearch  = "POST /common/appointmentManagement/v4/searchTimeSlot"
	routeApptBook    = "POST /common/appointmentManagement/v4/appointment"
	routeOrder       = "POST /hubco/tmf/productOrderingManagement/v4/productOrder"
	trackingHeader   = "APIGW-Tracking-Header"
	clientIDHeader   = "Apigw-Client-Id"
	uuidV4Expression = `^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`
)

// ─── the journey ─────────────────────────────────────────────────────────────

func TestFullJourneyAgainstMockBT(t *testing.T) {
	h := newHarness(t)
	ctx := ctxFor(tenantA)

	// API 2
	res, err := h.gateway.SearchAddresses(ctx, &pc.AddressSearchRequest{Postcode: "AB1 2CD", FuzzyMatch: true})
	if err != nil {
		t.Fatalf("address search: %v", err)
	}
	found := res.Response.(*pc.AddressSearchResponse)
	if len(found.Candidates) != 1 || found.Candidates[0].OpenreachAddress.NADID != "A00000000001" {
		t.Fatalf("candidates = %+v", found.Candidates)
	}
	if res.Provider != " BT-Wholesale " || res.ProviderAPIVersion == "" {
		t.Errorf("provenance = %+v", res)
	}

	// API 3
	res, err = h.gateway.CheckLineAvailability(ctx, &pc.LineAvailabilityRequest{OpenreachAddress: openreach()})
	if err != nil {
		t.Fatalf("line availability: %v", err)
	}
	if lines := res.Response.(*pc.LineAvailabilityResponse); len(lines.Technologies) != 3 || lines.Technologies[0].Available != pc.CapableYes {
		t.Errorf("line availability = %+v", lines)
	}

	// API 4
	res, err = h.gateway.RegisterAddress(ctx, &pc.AddressRegisterRequest{IdempotencyKey: "idem-addr-1", Address: pc.PostalAddress{
		BuildingNumber: "1", StreetName: "Example Lane", PostTown: "London", Postcode: "AB1 2CD", CountryCode: "GB"}})
	if err != nil {
		t.Fatalf("address registration: %v", err)
	}
	site := res.Response.(*pc.AddressRegisterResponse).SiteAddress
	if site.SiteAddressID != "R00000000001" {
		t.Errorf("site address = %+v", site)
	}

	// API 5 is gated: refused by the gateway, nothing sent.
	_, err = h.gateway.QualifyOffering(ctx, &pc.OfferingQualifyRequest{OpenreachAddress: openreach(), ProductFamilyRef: "zoiko-fibre-family"})
	if canonicalCode(t, err) != pc.ErrCodeUnsupported {
		t.Errorf("qualification = %v", err)
	}
	if n := len(h.bt.calls(routePOQ)); n != 0 {
		t.Errorf("qualification reached BT %d time(s)", n)
	}

	// API 6
	res, err = h.gateway.SearchAppointments(ctx, &pc.AppointmentSearchRequest{OpenreachAddress: openreach(),
		AccessTechnology: pc.AccessSOGEA, LineType: pc.LineExisting, EarliestStart: t0("2026-02-19T00:00:00Z")})
	if err != nil {
		t.Fatalf("appointment search: %v", err)
	}
	slot := res.Response.(*pc.AppointmentSearchResponse).Slots[0]

	// API 7
	res, err = h.gateway.BookAppointment(ctx, &pc.AppointmentBookRequest{IdempotencyKey: "idem-appt-1", OpenreachAddress: openreach(),
		AccessTechnology: pc.AccessSOGEA, LineType: pc.LineExisting, Slot: pc.AppointmentSlot{Start: slot.Start, End: slot.End}})
	if err != nil {
		t.Fatalf("appointment booking: %v", err)
	}
	booking := res.Response.(*pc.AppointmentBookingResult)
	if !booking.Confirmed || booking.Appointment.AppointmentID != "APPT-1" {
		t.Errorf("booking = %+v", booking)
	}

	// API 9
	order := orderRequest("idem-order-1")
	order.SiteAddress = site
	order.Appointment = &booking.Appointment
	res, err = h.gateway.SubmitOrder(ctx, order)
	if err != nil {
		t.Fatalf("order: %v", err)
	}
	placed := res.Response.(*pc.OrderSubmitResponse)
	if !placed.Accepted || placed.ProviderOrderReference != "BT-ORD-1" {
		t.Errorf("order = %+v", placed)
	}

	// ── what BT received ──
	if got := h.bt.tokenCalls.Load(); got != 1 {
		t.Errorf("token requests = %d, want 1 (cached across calls)", got)
	}
	uuidV4 := regexp.MustCompile(uuidV4Expression)
	tracking := map[string]bool{}
	for _, r := range h.bt.all() {
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			t.Errorf("%s %s: Authorization = %q", r.Method, r.Path, r.Header.Get("Authorization"))
		}
		id := r.Header.Get(trackingHeader)
		if !uuidV4.MatchString(id) || tracking[id] {
			t.Errorf("%s %s: tracking header %q is missing or reused", r.Method, r.Path, id)
		}
		tracking[id] = true
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("%s %s: Accept = %q", r.Method, r.Path, r.Header.Get("Accept"))
		}
		route := r.Method + " " + r.Path
		if (r.Header.Get(clientIDHeader) != "") != (route == routeOrder) {
			t.Errorf("%s: apigw-client-id = %q (orders only)", route, r.Header.Get(clientIDHeader))
		}
	}
	if len(tracking) != 6 {
		t.Errorf("%d requests reached BT, want 6", len(tracking))
	}

	search := h.bt.calls(routeSearch)[0]
	if search.Query["postcode"] != "AB1 2CD" || search.Query["isFuzzyMatch"] != "true" || search.Query["addressSource"] != "Openreach" {
		t.Errorf("search query = %v", search.Query)
	}
	line := h.bt.calls(routeLine)[0]
	if line.Query["NAD"] != "A00000000001" || line.Query["districtCode"] != "ZZ" || line.Header.Get("Destination-System") != "XMLGW" {
		t.Errorf("line availability = %v %v", line.Query, line.Header)
	}
	if reg := h.bt.calls(routeRegister)[0]; reg.Header.Get("target") != "Enterprise-ROBT" || reg.Header.Get("Content-Type") != "application/json" {
		t.Errorf("registration headers = %v", reg.Header)
	}
	for _, route := range []string{routeApptSearch, routeApptBook} {
		if got := h.bt.calls(route)[0].Header.Get("productFamily"); got != "FAMILY-HDR" {
			t.Errorf("%s productFamily = %q", route, got)
		}
	}
	sent := h.bt.calls(routeOrder)[0]
	if sent.Header.Get(clientIDHeader) != testGatewayID {
		t.Errorf("apigw-client-id = %q", sent.Header.Get(clientIDHeader))
	}
	var body map[string]any
	_ = json.Unmarshal(sent.Body, &body)
	item := body["productOrderItem"].([]any)[0].(map[string]any)
	contact := item["product"].(map[string]any)["relatedParty"].([]any)[0].(map[string]any)
	if contact["givenName"] != "Zelda" || contact["familyName"] != "Quixote" {
		t.Errorf("BT did not receive the resolved contact: %v", contact)
	}
	if body["relatedParty"].([]any)[0].(map[string]any)["id"] != "CUG-TENANT-A" {
		t.Errorf("CUG = %v", body["relatedParty"])
	}

	// ── what we kept ──
	h.assertNoPII(t)
	if len(h.ledger.rows) != 6 {
		t.Errorf("ledger rows = %d, want 6", len(h.ledger.rows))
	}
	for _, row := range h.ledger.rows {
		if row.Outcome != dominv.OutcomeSuccess {
			t.Errorf("%s outcome = %s", row.OperationName, row.Outcome)
		}
		if strings.Contains(row.RequestURL, "AB1") || strings.Contains(row.RequestURL, "A00000000001") {
			t.Errorf("%s: query values must be redacted in the ledger URL: %s", row.OperationName, row.RequestURL)
		}
	}
}

// assertNoPII scans everything this service keeps: ledger rows, DLQ records,
// idempotency results and log output.
func (h *harness) assertNoPII(t *testing.T) {
	t.Helper()
	blob, _ := json.Marshal(h.ledger.rows)
	if piiPattern.Match(blob) {
		t.Errorf("ledger holds contact data: %s", blob)
	}
	blob, _ = json.Marshal(h.dlq.items)
	if piiPattern.Match(blob) {
		t.Errorf("DLQ holds contact data: %s", blob)
	}
	h.keys.mu.Lock()
	for k, c := range h.keys.claims {
		if piiPattern.Match(c.ResultJSON) || piiPattern.MatchString(c.ErrorMessage) {
			t.Errorf("idempotency claim %s holds contact data: %s %s", k, c.ResultJSON, c.ErrorMessage)
		}
	}
	h.keys.mu.Unlock()
	if piiPattern.Match(h.logs.Bytes()) {
		t.Errorf("logs hold contact data:\n%s", h.logs.String())
	}
	for _, secret := range []string{testClientSecret, testToken, testGatewayID} {
		if strings.Contains(h.logs.String(), secret) {
			t.Errorf("logs hold a credential")
		}
	}
}

// ─── retry and idempotency ───────────────────────────────────────────────────

const piiError = `{"code":"ERR-17","message":"Contact Zelda Quixote zelda.quixote@example.invalid rejected","errorMessage":[{"subCode":"500-01","reason":"Zelda"}]}`

func TestWritesAreAttemptedOnceAndNeverDeadLettered(t *testing.T) {
	h := newHarness(t)
	ctx := ctxFor(tenantA)
	for _, route := range []string{routeRegister, routeApptBook, routeOrder, routeApptSearch} {
		h.bt.fail(route, 503, piiError)
	}

	_, err := h.gateway.RegisterAddress(ctx, &pc.AddressRegisterRequest{IdempotencyKey: "k-addr", Address: pc.PostalAddress{
		BuildingNumber: "1", StreetName: "Example Lane", PostTown: "London", Postcode: "AB1 2CD"}})
	if canonicalCode(t, err) != pc.ErrCodeOutcomeUnknown {
		t.Errorf("registration after 503 = %v", err)
	}
	_, err = h.gateway.BookAppointment(ctx, &pc.AppointmentBookRequest{IdempotencyKey: "k-appt", OpenreachAddress: openreach(),
		AccessTechnology: pc.AccessSOGEA, LineType: pc.LineNew,
		Slot: pc.AppointmentSlot{Start: t0("2026-02-20T08:00:00Z"), End: t0("2026-02-20T13:00:00Z")}})
	if canonicalCode(t, err) != pc.ErrCodeOutcomeUnknown {
		t.Errorf("booking after 503 = %v", err)
	}
	_, err = h.gateway.SubmitOrder(ctx, orderRequest("k-order"))
	if canonicalCode(t, err) != pc.ErrCodeOutcomeUnknown {
		t.Errorf("order after 503 = %v", err)
	}
	_, err = h.gateway.SearchAppointments(ctx, &pc.AppointmentSearchRequest{OpenreachAddress: openreach(),
		AccessTechnology: pc.AccessSOGEA, LineType: pc.LineNew, EarliestStart: t0("2026-02-19T00:00:00Z")})
	if err == nil {
		t.Error("appointment search after 503 succeeded")
	}

	for _, route := range []string{routeRegister, routeApptBook, routeOrder, routeApptSearch} {
		if n := len(h.bt.calls(route)); n != 1 {
			t.Errorf("%s was sent %d times, want exactly 1 despite is_retryable=true and 3 permitted attempts", route, n)
		}
	}
	if len(h.dlq.items) != 0 {
		t.Errorf("non-retryable operations were dead-lettered: %+v", h.dlq.items)
	}
	for _, row := range h.ledger.rows {
		if row.OperationName != "bt_appointment_search_time_slot" && row.Outcome != dominv.OutcomeOutcomeUnknown {
			t.Errorf("%s outcome = %s, want OUTCOME_UNKNOWN", row.OperationName, row.Outcome)
		}
		if row.ProviderResultCode != "ERR-17" && row.ProviderResultCode != "500-01" {
			t.Errorf("%s kept code %q", row.OperationName, row.ProviderResultCode)
		}
	}
	h.assertNoPII(t)
}

// A booking BT accepts without a readable window is not usable and may hold
// an engineer: through the whole gateway it is OUTCOME_UNKNOWN, sent once and
// never dead-lettered, even though BT said "confirmed".
func TestABookingWithoutAWindowIsAnUnknownOutcomeEndToEnd(t *testing.T) {
	h := newHarness(t)
	ctx := ctxFor(tenantA)
	h.bt.fail(routeApptBook, 201, `{"id":"APPT-9","BESAppointmentId":"APPT-9","state":"confirmed"}`)

	res, err := h.gateway.BookAppointment(ctx, &pc.AppointmentBookRequest{IdempotencyKey: "k-appt-nowindow",
		OpenreachAddress: openreach(), AccessTechnology: pc.AccessSOGEA, LineType: pc.LineExisting,
		Slot: pc.AppointmentSlot{Start: t0("2026-02-20T08:00:00Z"), End: t0("2026-02-20T13:00:00Z")}})
	if canonicalCode(t, err) != pc.ErrCodeOutcomeUnknown || res != nil {
		t.Fatalf("booking without a window: res=%v err=%v, want OUTCOME_UNKNOWN", res, err)
	}
	calls := h.bt.calls(routeApptBook)
	if len(calls) != 1 {
		t.Fatalf("booking was sent %d times, want exactly 1", len(calls))
	}
	if len(h.dlq.items) != 0 {
		t.Errorf("an unknown-outcome booking was dead-lettered: %+v", h.dlq.items)
	}
	// The documented SOGEA value reached BT.
	var body map[string]any
	if err := json.Unmarshal(calls[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	chars := body["relatedEntity"].([]any)[0].(map[string]any)["product"].(map[string]any)["characteristic"].([]any)
	if v := chars[0].(map[string]any)["value"]; v != "SOGEA Existing Line" {
		t.Errorf("AccessTechnology sent = %v, want \"SOGEA Existing Line\"", v)
	}
}

// A successful order's ledger row carries BT's order id, so a later
// notification can be correlated with it. No other BT answer records one,
// though address registration and appointment booking answers carry an id.
func TestOnlyASuccessfulOrderRecordsBTsOrderID(t *testing.T) {
	h := newHarness(t)
	ctx := ctxFor(tenantA)
	if _, err := h.gateway.RegisterAddress(ctx, &pc.AddressRegisterRequest{IdempotencyKey: "k-txn-addr", Address: pc.PostalAddress{
		BuildingNumber: "1", StreetName: "Example Lane", PostTown: "London", Postcode: "AB1 2CD"}}); err != nil {
		t.Fatalf("registration: %v", err)
	}
	if _, err := h.gateway.BookAppointment(ctx, &pc.AppointmentBookRequest{IdempotencyKey: "k-txn-appt",
		OpenreachAddress: openreach(), AccessTechnology: pc.AccessFTTP, LineType: pc.LineNew,
		Slot: pc.AppointmentSlot{Start: t0("2026-02-20T08:00:00Z"), End: t0("2026-02-20T13:00:00Z")}}); err != nil {
		t.Fatalf("booking: %v", err)
	}
	if _, err := h.gateway.SubmitOrder(ctx, orderRequest("k-txn-order")); err != nil {
		t.Fatalf("order: %v", err)
	}
	seen := map[string]string{}
	for _, row := range h.ledger.rows {
		seen[row.OperationName] = row.ProviderTransactionID
	}
	want := map[string]string{
		"bt_product_order_create":      "BT-ORD-1",
		"bt_geographic_address_create": "",
		"bt_appointment_create":        "",
	}
	for op, id := range want {
		got, ok := seen[op]
		if !ok {
			t.Errorf("no ledger row for %s: %v", op, seen)
			continue
		}
		if got != id {
			t.Errorf("%s provider_transaction_id = %q, want %q", op, got, id)
		}
	}

	// A refused order records nothing.
	h2 := newHarness(t)
	h2.bt.fail(routeOrder, 400, `{"id":"BT-ORD-X","externalId":"ZN-ORDER-1","code":"ERR-1"}`)
	if _, err := h2.gateway.SubmitOrder(ctx, orderRequest("k-txn-refused")); err == nil {
		t.Fatal("a 400 order succeeded")
	}
	for _, row := range h2.ledger.rows {
		if row.ProviderTransactionID != "" {
			t.Errorf("%s recorded %q from a refused answer", row.OperationName, row.ProviderTransactionID)
		}
	}
}

func (h *harness) orderRows() []dominv.Record {
	h.ledger.mu.Lock()
	defer h.ledger.mu.Unlock()
	var out []dominv.Record
	for _, r := range h.ledger.rows {
		if r.OperationName == "bt_product_order_create" {
			out = append(out, r)
		}
	}
	return out
}

func TestAMatchingOrderAnswerRecordsBTsOrderIDForCorrelation(t *testing.T) {
	h := newHarness(t)
	result, err := h.gateway.SubmitOrder(ctxFor(tenantA), orderRequest("k-echo"))
	if err != nil {
		t.Fatalf("order: %v", err)
	}
	resp := result.Response.(*pc.OrderSubmitResponse)
	if !resp.Accepted || resp.OrderReference != "ZN-ORDER-1" || resp.ProviderOrderReference != "BT-ORD-1" {
		t.Errorf("order = %+v", resp)
	}
	rows := h.orderRows()
	if len(rows) != 1 || rows[0].ProviderTransactionID != "BT-ORD-1" {
		t.Fatalf("order rows = %+v", rows)
	}
	if got := h.matches.seen(); len(got) != 1 || got[0] != "BT-ORD-1" {
		t.Errorf("correlated = %v, want [BT-ORD-1]", got)
	}
}

func TestAMismatchedOrderAnswerIsUnknownAndNeverRecorded(t *testing.T) {
	for name, body := range map[string]string{
		"another reference":     `{"id":"BT-ORD-9","externalId":"ZN-ORDER-2","state":"acknowledged"}`,
		"no reference":          `{"id":"BT-ORD-9","state":"acknowledged"}`,
		"blank reference":       `{"id":"BT-ORD-9","externalId":" ","state":"acknowledged"}`,
		"reference of a prefix": `{"id":"BT-ORD-9","externalId":"ZN-ORDER-10","state":"acknowledged"}`,
	} {
		h := newHarness(t)
		h.bt.fail(routeOrder, 201, body)
		result, err := h.gateway.SubmitOrder(ctxFor(tenantA), orderRequest("k-mismatch"))
		if result != nil {
			t.Errorf("%s: a mismatched answer was reported: %+v", name, result.Response)
		}
		if canonicalCode(t, err) != pc.ErrCodeOutcomeUnknown {
			t.Errorf("%s: err = %v, want OUTCOME_UNKNOWN", name, err)
		}
		rows := h.orderRows()
		if len(rows) != 1 || rows[0].ProviderTransactionID != "" {
			t.Errorf("%s: order rows = %+v, want one with no provider_transaction_id", name, rows)
		}
		if got := h.matches.seen(); len(got) != 0 {
			t.Errorf("%s: correlated %v from a mismatched answer", name, got)
		}

		// A retry under the same key is not sent, and is not reported accepted.
		result, err = h.gateway.SubmitOrder(ctxFor(tenantA), orderRequest("k-mismatch"))
		if result != nil || canonicalCode(t, err) != pc.ErrCodeOutcomeUnknown {
			t.Errorf("%s: replay = %+v, %v; want OUTCOME_UNKNOWN", name, result, err)
		}
		if n := len(h.bt.calls(routeOrder)); n != 1 {
			t.Errorf("%s: %d orders sent, want 1", name, n)
		}
	}
}

func TestAnUnacknowledgedOrderIsNotRecordedOrReplayedAsAccepted(t *testing.T) {
	h := newHarness(t)
	h.bt.fail(routeOrder, 201, `{"id":"BT-ORD-9","externalId":"ZN-ORDER-1","state":"inProgress"}`)
	result, err := h.gateway.SubmitOrder(ctxFor(tenantA), orderRequest("k-unacked"))
	if err != nil {
		t.Fatalf("order: %v", err)
	}
	if resp := result.Response.(*pc.OrderSubmitResponse); resp.Accepted || resp.State != pc.OrderUnknown {
		t.Errorf("order = %+v, want not accepted", resp)
	}
	if rows := h.orderRows(); len(rows) != 1 || rows[0].ProviderTransactionID != "" {
		t.Errorf("order rows = %+v", rows)
	}
	if _, err := h.gateway.SubmitOrder(ctxFor(tenantA), orderRequest("k-unacked")); canonicalCode(t, err) != pc.ErrCodeOutcomeUnknown {
		t.Errorf("replay = %v, want OUTCOME_UNKNOWN", err)
	}
	if n := len(h.bt.calls(routeOrder)); n != 1 {
		t.Errorf("%d orders sent, want 1", n)
	}
}

func TestASuccessfulOrderReplayReturnsTheOriginalResultWithoutSending(t *testing.T) {
	h := newHarness(t)
	ctx := ctxFor(tenantA)
	first, err := h.gateway.SubmitOrder(ctx, orderRequest("k-replay"))
	if err != nil {
		t.Fatalf("order: %v", err)
	}
	again, err := h.gateway.SubmitOrder(ctx, orderRequest("k-replay"))
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if n := len(h.bt.calls(routeOrder)); n != 1 {
		t.Fatalf("%d orders sent, want 1", n)
	}
	resp := again.Response.(*pc.OrderSubmitResponse)
	if !again.Replayed || first.Replayed || again.InvocationID != first.InvocationID {
		t.Errorf("replayed=%v first.replayed=%v invocation %q vs %q", again.Replayed, first.Replayed, again.InvocationID, first.InvocationID)
	}
	if !resp.Accepted || resp.State != pc.OrderAcknowledged || resp.ProviderOrderReference != "BT-ORD-1" || resp.OrderReference != "ZN-ORDER-1" {
		t.Errorf("replayed order = %+v", resp)
	}
	// Nothing new reached the ledger or was correlated.
	if rows := h.orderRows(); len(rows) != 1 {
		t.Errorf("order rows = %d, want 1", len(rows))
	}
	if got := h.matches.seen(); len(got) != 1 {
		t.Errorf("correlated = %v, want one", got)
	}
}

func TestAnUnknownOrderOutcomeStaysUnknownOnReplay(t *testing.T) {
	h := newHarness(t)
	ctx := ctxFor(tenantA)
	h.bt.fail(routeOrder, 503, `{"code":"UNAVAILABLE"}`)
	if _, err := h.gateway.SubmitOrder(ctx, orderRequest("k-unknown")); canonicalCode(t, err) != pc.ErrCodeOutcomeUnknown {
		t.Fatalf("first = %v, want OUTCOME_UNKNOWN", err)
	}
	// BT would now answer, but the key's first call reached BT: nothing is sent.
	h.bt.mu.Lock()
	delete(h.bt.failWith, routeOrder)
	h.bt.mu.Unlock()
	result, err := h.gateway.SubmitOrder(ctx, orderRequest("k-unknown"))
	if result != nil || canonicalCode(t, err) != pc.ErrCodeOutcomeUnknown {
		t.Errorf("replay = %+v, %v; want OUTCOME_UNKNOWN", result, err)
	}
	if n := len(h.bt.calls(routeOrder)); n != 1 {
		t.Errorf("%d orders sent, want 1", n)
	}
}

func TestAReusedOrderKeyWithADifferentPayloadIsRefused(t *testing.T) {
	h := newHarness(t)
	ctx := ctxFor(tenantA)
	if _, err := h.gateway.SubmitOrder(ctx, orderRequest("k-reuse")); err != nil {
		t.Fatalf("order: %v", err)
	}
	other := orderRequest("k-reuse")
	other.ProductOfferingRef = "zoiko-fibre-80"
	other.ContractTerm.Length = 12
	result, err := h.gateway.SubmitOrder(ctx, other)
	if result != nil || err == nil {
		t.Fatalf("a reused key with a different order = %+v, %v", result, err)
	}
	if !strings.Contains(err.Error(), invocationUC.ErrIdempotencyKeyReused.Error()) {
		t.Errorf("err = %v, want the key-reuse refusal", err)
	}
	if n := len(h.bt.calls(routeOrder)); n != 1 {
		t.Errorf("%d orders sent, want 1", n)
	}
}

func registration(key string) *pc.AddressRegisterRequest {
	return &pc.AddressRegisterRequest{IdempotencyKey: key, Address: pc.PostalAddress{
		BuildingNumber: "1", StreetName: "Example Lane", PostTown: "London", Postcode: "AB1 2CD"}}
}

func (h *harness) registrationRows() []dominv.Record {
	h.ledger.mu.Lock()
	defer h.ledger.mu.Unlock()
	var out []dominv.Record
	for _, r := range h.ledger.rows {
		if r.OperationName == "bt_geographic_address_create" {
			out = append(out, r)
		}
	}
	return out
}

func TestASuccessfulRegistrationReplayReturnsTheSiteAddressWithoutSending(t *testing.T) {
	h := newHarness(t)
	ctx := ctxFor(tenantA)
	first, err := h.gateway.RegisterAddress(ctx, registration("k-reg"))
	if err != nil {
		t.Fatalf("registration: %v", err)
	}
	again, err := h.gateway.RegisterAddress(ctx, registration("k-reg"))
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if n := len(h.bt.calls(routeRegister)); n != 1 {
		t.Fatalf("%d registrations sent, want 1", n)
	}
	if first.Replayed || !again.Replayed || again.InvocationID != first.InvocationID {
		t.Errorf("replayed=%v first.replayed=%v invocation %q vs %q", again.Replayed, first.Replayed, again.InvocationID, first.InvocationID)
	}
	got := again.Response.(*pc.AddressRegisterResponse)
	if got.SiteAddress.SiteAddressID != "R00000000001" || got.Address != (pc.PostalAddress{}) {
		t.Errorf("replayed registration = %+v", got)
	}
	if live := first.Response.(*pc.AddressRegisterResponse); live.SiteAddress != got.SiteAddress {
		t.Errorf("replay %+v differs from the original %+v", got.SiteAddress, live.SiteAddress)
	}

	// The site address id is replay data only: never a transaction id, never
	// offered for notification matching.
	rows := h.registrationRows()
	if len(rows) != 1 || rows[0].ProviderTransactionID != "" {
		t.Errorf("registration rows = %+v", rows)
	}
	if got := h.matches.seen(); len(got) != 0 {
		t.Errorf("correlated %v from a registration", got)
	}
}

func TestAnUncertainRegistrationStaysUnknownOnReplay(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		body   string
	}{
		"BT unavailable":       {503, `{"code":"UNAVAILABLE"}`},
		"BT refused":           {400, `{"code":"ERR-1"}`},
		"no id":                {201, `{"streetNr":"1","postcode":"AB1 2CD"}`},
		"blank id":             {201, `{"id":"  "}`},
		"malformed answer":     {201, `<html>ok</html>`},
		"id over replay bound": {201, `{"id":"` + strings.Repeat("9", 65) + `"}`},
	} {
		h := newHarness(t)
		ctx := ctxFor(tenantA)
		h.bt.fail(routeRegister, c.status, c.body)
		_, _ = h.gateway.RegisterAddress(ctx, registration("k-reg-uncertain"))
		// BT would now answer normally, but the key's first call reached BT.
		h.bt.mu.Lock()
		delete(h.bt.failWith, routeRegister)
		h.bt.mu.Unlock()
		result, err := h.gateway.RegisterAddress(ctx, registration("k-reg-uncertain"))
		if result != nil || canonicalCode(t, err) != pc.ErrCodeOutcomeUnknown {
			t.Errorf("%s: replay = %+v, %v; want OUTCOME_UNKNOWN", name, result, err)
		}
		if n := len(h.bt.calls(routeRegister)); n != 1 {
			t.Errorf("%s: %d registrations sent, want 1", name, n)
		}
	}
}

func TestARegistrationTimeoutStaysUnknownOnReplay(t *testing.T) {
	h := newHarness(t)
	ctx := ctxFor(tenantA)
	// BT receives the registration and answers after the connector's limit.
	h.conns.rows[0].TimeoutMs = 300
	h.bt.slow(routeRegister, 900*time.Millisecond)
	result, err := h.gateway.RegisterAddress(ctx, registration("k-reg-timeout"))
	if result != nil || !unknownNotRetryable(t, err) {
		t.Fatalf("a timed-out registration = %+v, %v; want OUTCOME_UNKNOWN, not retryable", result, err)
	}
	if rows := h.registrationRows(); len(rows) != 1 || rows[0].Outcome != dominv.OutcomeOutcomeUnknown {
		t.Errorf("ledger rows = %+v, want one OUTCOME_UNKNOWN", rows)
	}
	result, err = h.gateway.RegisterAddress(ctx, registration("k-reg-timeout"))
	if result != nil || canonicalCode(t, err) != pc.ErrCodeOutcomeUnknown {
		t.Errorf("replay = %+v, %v; want OUTCOME_UNKNOWN", result, err)
	}
	if n := len(h.bt.calls(routeRegister)); n != 1 {
		t.Errorf("%d registrations sent, want 1", n)
	}
}

// unknownNotRetryable reports whether err is OUTCOME_UNKNOWN, not retryable.
func unknownNotRetryable(t *testing.T, err error) bool {
	t.Helper()
	var ce *pc.Error
	return errors.As(err, &ce) && ce.Code == pc.ErrCodeOutcomeUnknown && !ce.Retryable
}

func booking(key string) *pc.AppointmentBookRequest {
	return &pc.AppointmentBookRequest{IdempotencyKey: key, OpenreachAddress: openreach(),
		AccessTechnology: pc.AccessSOGEA, LineType: pc.LineNew,
		Slot: pc.AppointmentSlot{Start: t0("2026-02-20T08:00:00Z"), End: t0("2026-02-20T13:00:00Z")}}
}

// Appointment booking has no replay of its own: a repeat of a timed-out
// booking is answered from the recorded outcome, which must stay unknown.
func TestATimedOutBookingIsUnknownLiveAndOnReplay(t *testing.T) {
	h := newHarness(t)
	ctx := ctxFor(tenantA)
	h.conns.rows[0].TimeoutMs = 300
	h.bt.slow(routeApptBook, 900*time.Millisecond)
	for _, attempt := range []string{"live", "replay"} {
		result, err := h.gateway.BookAppointment(ctx, booking("k-appt-timeout"))
		if result != nil || !unknownNotRetryable(t, err) {
			t.Errorf("%s: a timed-out booking = %+v, %v; want OUTCOME_UNKNOWN, not retryable", attempt, result, err)
		}
	}
	if n := len(h.bt.calls(routeApptBook)); n != 1 {
		t.Errorf("%d bookings sent, want 1", n)
	}
}

// A connection that is refused sent nothing: retryable PROVIDER_UNAVAILABLE.
func TestARefusedConnectionToBTStaysProviderUnavailable(t *testing.T) {
	h := newHarness(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "https://" + ln.Addr().String()
	_ = ln.Close()
	h.conns.rows[0].BaseURL = closed
	_, err = h.gateway.RegisterAddress(ctxFor(tenantA), registration("k-reg-refused"))
	var ce *pc.Error
	if !errors.As(err, &ce) || ce.Code != pc.ErrCodeProviderUnavailable || !ce.Retryable {
		t.Fatalf("a refused connection = %v; want retryable PROVIDER_UNAVAILABLE", err)
	}
	if rows := h.registrationRows(); len(rows) != 1 || rows[0].Outcome != dominv.OutcomeTransportError {
		t.Errorf("ledger rows = %+v, want one TRANSPORT_ERROR", rows)
	}
}

// A read that times out is unchanged: retried, then PROVIDER_UNAVAILABLE.
func TestATimedOutReadStaysProviderUnavailable(t *testing.T) {
	h := newHarness(t)
	h.conns.rows[0].TimeoutMs = 300
	h.bt.slow(routeLine, 900*time.Millisecond)
	_, err := h.gateway.CheckLineAvailability(ctxFor(tenantA), &pc.LineAvailabilityRequest{OpenreachAddress: openreach()})
	var ce *pc.Error
	if !errors.As(err, &ce) || ce.Code != pc.ErrCodeProviderUnavailable || !ce.Retryable {
		t.Fatalf("a timed-out read = %v; want retryable PROVIDER_UNAVAILABLE", err)
	}
	// Counted on the ledger: under load a short attempt can end before its
	// request reaches the mock, so BT's count is not exact.
	h.ledger.mu.Lock()
	defer h.ledger.mu.Unlock()
	if len(h.ledger.rows) != 1 || h.ledger.rows[0].Attempts != 3 || h.ledger.rows[0].Outcome != dominv.OutcomeTimeout {
		t.Errorf("ledger rows = %+v, want one TIMEOUT row of 3 attempts", h.ledger.rows)
	}
}

// BT starts answering and the connection drops part-way through the body. A
// 2xx or 5xx may sit on top of an applied write: OUTCOME_UNKNOWN. A 4xx is
// BT's refusal and stands, whatever part of its body arrived.
func TestACutAnswerToARegistration(t *testing.T) {
	cases := []struct {
		status int
		body   string
		cutAt  int
		want   pc.ErrorCode
	}{
		{201, samples[routeRegister].body, 0, pc.ErrCodeOutcomeUnknown},
		{201, samples[routeRegister].body, 10, pc.ErrCodeOutcomeUnknown},
		{503, `{"code":"500-01","message":"down"}`, 5, pc.ErrCodeOutcomeUnknown},
		{409, `{"code":"ERR-17","message":"refused"}`, 0, pc.ErrCodeDeclined},
		{409, `{"code":"ERR-17","message":"refused"}`, 12, pc.ErrCodeDeclined},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%d after %d bytes", c.status, c.cutAt), func(t *testing.T) {
			h := newHarness(t)
			h.bt.fail(routeRegister, c.status, c.body)
			h.bt.cutAfter(routeRegister, c.cutAt)
			result, err := h.gateway.RegisterAddress(ctxFor(tenantA), registration("k-reg-cut"))
			if result != nil || canonicalCode(t, err) != c.want {
				t.Errorf("cut answer = %+v, %v; want %s", result, err, c.want)
			}
			if c.want == pc.ErrCodeOutcomeUnknown && !unknownNotRetryable(t, err) {
				t.Errorf("OUTCOME_UNKNOWN must not be retryable: %v", err)
			}
			if rows := h.registrationRows(); len(rows) != 1 || rows[0].Outcome != dominv.OutcomeOutcomeUnknown {
				t.Errorf("ledger rows = %+v, want one OUTCOME_UNKNOWN", rows)
			}
			if n := len(h.bt.calls(routeRegister)); n != 1 {
				t.Errorf("%d registrations sent, want 1", n)
			}
		})
	}
}

func TestAReusedRegistrationKeyWithADifferentAddressIsRefused(t *testing.T) {
	h := newHarness(t)
	ctx := ctxFor(tenantA)
	if _, err := h.gateway.RegisterAddress(ctx, registration("k-reg-reuse")); err != nil {
		t.Fatalf("registration: %v", err)
	}
	other := registration("k-reg-reuse")
	other.Address.BuildingNumber = "2"
	result, err := h.gateway.RegisterAddress(ctx, other)
	if result != nil || err == nil || !strings.Contains(err.Error(), invocationUC.ErrIdempotencyKeyReused.Error()) {
		t.Fatalf("a reused key with a different address = %+v, %v", result, err)
	}
	if n := len(h.bt.calls(routeRegister)); n != 1 {
		t.Errorf("%d registrations sent, want 1", n)
	}
}

func TestReadsAreRetriedWithAFreshTrackingHeader(t *testing.T) {
	h := newHarness(t)
	h.bt.fail(routeLine, 503, piiError)
	_, err := h.gateway.CheckLineAvailability(ctxFor(tenantA), &pc.LineAvailabilityRequest{OpenreachAddress: openreach()})
	if canonicalCode(t, err) != pc.ErrCodeProviderUnavailable {
		t.Errorf("line availability after 503s = %v", err)
	}
	calls := h.bt.calls(routeLine)
	if len(calls) != 3 {
		t.Fatalf("line availability sent %d times, want 3", len(calls))
	}
	ids := map[string]bool{}
	for _, c := range calls {
		ids[c.Header.Get(trackingHeader)] = true
	}
	if len(ids) != 3 {
		t.Errorf("tracking header reused across retries: %v", ids)
	}
	// A failed read is dead-lettered for replay, without BT's prose.
	if len(h.dlq.items) != 1 {
		t.Errorf("DLQ items = %d, want 1", len(h.dlq.items))
	}
	h.assertNoPII(t)
}

func TestAnIdempotencyKeyPlacesOneOrder(t *testing.T) {
	h := newHarness(t)
	ctx := ctxFor(tenantA)
	if _, err := h.gateway.SubmitOrder(ctx, orderRequest("idem-once")); err != nil {
		t.Fatal(err)
	}
	// The same request again, as a client retry would send it.
	_, _ = h.gateway.SubmitOrder(ctx, orderRequest("idem-once"))
	if n := len(h.bt.calls(routeOrder)); n != 1 {
		t.Errorf("one key placed %d orders", n)
	}

	// The contact is part of the body BT receives, so resolving different
	// values under the same key is a different request, and is refused.
	h.contacts.byRef["contact-ref-1"] = pc.SiteContact{GivenName: "Other", FamilyName: "Person", Email: "other@example.invalid"}
	if _, err := h.gateway.SubmitOrder(ctx, orderRequest("idem-once")); err == nil {
		t.Error("a reused key with a different contact must be refused")
	}
	if n := len(h.bt.calls(routeOrder)); n != 1 {
		t.Errorf("a reused key reached BT: %d orders", n)
	}

	// Writes without a key never reach BT.
	if _, err := h.gateway.SubmitOrder(ctx, orderRequest("")); canonicalCode(t, err) != pc.ErrCodeInvalidRequest {
		t.Errorf("order without a key = %v", err)
	}
}

// ─── configuration ───────────────────────────────────────────────────────────

func TestOrderFailsClosedWithoutAClientID(t *testing.T) {
	h := newHarness(t, withoutClientID())
	_, err := h.gateway.SubmitOrder(ctxFor(tenantA), orderRequest("k1"))
	if canonicalCode(t, err) != pc.ErrCodeUnsupported {
		t.Errorf("order without apigw-client-id = %v", err)
	}
	if n := len(h.bt.calls(routeOrder)); n != 0 {
		t.Errorf("order sent without apigw-client-id")
	}
	// Reads do not need it.
	if _, err := h.gateway.SearchAddresses(ctxFor(tenantA), &pc.AddressSearchRequest{Postcode: "AB1 2CD"}); err != nil {
		t.Errorf("address search: %v", err)
	}
	// A refused key is released: the same order may be sent once configured.
	if len(h.keys.claims) != 0 {
		t.Errorf("claims = %v", h.keys.claims)
	}
}

// WithBroadbandWrites(nil) enables no write at all, not only no order.
func TestOrderFailsClosedWithoutAContactResolver(t *testing.T) {
	h := newHarness(t, withoutResolver())
	_, err := h.gateway.SubmitOrder(ctxFor(tenantA), orderRequest("k1"))
	if canonicalCode(t, err) != pc.ErrCodeUnsupported {
		t.Errorf("order without a resolver = %v", err)
	}
	_, err = h.gateway.RegisterAddress(ctxFor(tenantA), &pc.AddressRegisterRequest{IdempotencyKey: "k2", Address: pc.PostalAddress{
		BuildingNumber: "1", StreetName: "Example Lane", PostTown: "London", Postcode: "AB1 2CD"}})
	if canonicalCode(t, err) != pc.ErrCodeUnsupported {
		t.Errorf("registration without a resolver = %v", err)
	}
	if len(h.bt.all()) != 0 || len(h.ledger.rows) != 0 || h.bt.tokenCalls.Load() != 0 {
		t.Error("a write without a resolver reached the invocation layer")
	}
}

func TestOrderFailsClosedOnAnUnresolvableOrIncompleteContact(t *testing.T) {
	h := newHarness(t)
	h.contacts.err = errors.New("lookup failed for Zelda Quixote")
	if _, err := h.gateway.SubmitOrder(ctxFor(tenantA), orderRequest("k1")); canonicalCode(t, err) != pc.ErrCodeInvalidRequest {
		t.Errorf("unresolvable contact = %v", err)
	}
	h.contacts.err = nil
	h.contacts.byRef["contact-ref-1"] = pc.SiteContact{GivenName: "Zelda", FamilyName: "Quixote"}
	_, err := h.gateway.SubmitOrder(ctxFor(tenantA), orderRequest("k2"))
	if canonicalCode(t, err) != pc.ErrCodeInvalidRequest || piiPattern.MatchString(err.Error()) {
		t.Errorf("contact without email = %v", err)
	}
	if len(h.bt.all()) != 0 {
		t.Error("an order with no usable contact reached BT")
	}
	h.assertNoPII(t)
}

func TestWritesAreRefusedUnlessEnabled(t *testing.T) {
	h := newHarness(t, withoutWrites())
	ctx := ctxFor(tenantA)
	_, err := h.gateway.SubmitOrder(ctx, orderRequest("k1"))
	if canonicalCode(t, err) != pc.ErrCodeUnsupported {
		t.Errorf("order = %v", err)
	}
	_, err = h.gateway.RegisterAddress(ctx, &pc.AddressRegisterRequest{IdempotencyKey: "k2", Address: pc.PostalAddress{
		BuildingNumber: "1", StreetName: "Example Lane", PostTown: "London", Postcode: "AB1 2CD"}})
	if canonicalCode(t, err) != pc.ErrCodeUnsupported {
		t.Errorf("registration = %v", err)
	}
	if len(h.bt.all()) != 0 || h.contacts.calls.Load() != 0 {
		t.Error("a write reached BT, or a contact was resolved, with writes disabled")
	}
}

func TestMissingMappingRefusesBeforeDispatch(t *testing.T) {
	h := newHarness(t)
	delete(h.maps.entries, "bt-a|BILLING_CODE|bt.cug_id")
	_, err := h.gateway.SubmitOrder(ctxFor(tenantA), orderRequest("k1"))
	if canonicalCode(t, err) != pc.ErrCodeUnsupported {
		t.Errorf("order without a CUG = %v", err)
	}
	if len(h.bt.all()) != 0 || len(h.ledger.rows) != 0 {
		t.Error("an unconfigured order reached the invocation layer")
	}
}

// ─── isolation ───────────────────────────────────────────────────────────────

func TestEachTenantUsesItsOwnConnectorAndConfiguration(t *testing.T) {
	h := newHarness(t)
	if _, err := h.gateway.SubmitOrder(ctxFor(tenantB), orderRequest("k-b")); err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	_ = json.Unmarshal(h.bt.calls(routeOrder)[0].Body, &body)
	if cug := body["relatedParty"].([]any)[0].(map[string]any)["id"]; cug != "CUG-TENANT-B" {
		t.Errorf("tenant B's order carried CUG %v", cug)
	}
	if h.ledger.rows[0].ConnectorID != "bt-b" || h.ledger.rows[0].TenantID != tenantB {
		t.Errorf("ledger = %+v", h.ledger.rows[0])
	}

	// A tenant with no BT connector reaches nothing.
	_, err := h.gateway.SearchAddresses(ctxFor("33333333-3333-3333-3333-333333333333"), &pc.AddressSearchRequest{Postcode: "AB1 2CD"})
	if canonicalCode(t, err) != pc.ErrCodeUnsupported {
		t.Errorf("tenant without a connector = %v", err)
	}
}

// ─── other providers ─────────────────────────────────────────────────────────

// The decorator is BT's alone: another provider's request on the same gateway
// carries neither BT header, and a Nexus-style connector behaves as before.
func TestOtherProvidersGetNoBTHeaders(t *testing.T) {
	h := newHarness(t)
	other := connector.Connector{
		ConnectorID: "nx-a", TenantID: tenantA, ConnectorType: "MVNE", ProviderName: "nexus",
		Status: connector.StatusActive, BaseURL: h.bt.srv.URL, AuthType: "API_KEY", VaultCredentialPath: "vault/nx-a",
	}
	h.conns.rows = append(h.conns.rows, other)
	h.creds.byPath["vault/nx-a"] = &domcred.Credential{Value: "nexus-key"}
	ops := seedMatrix()
	ops.rows["nx-a|nexus_probe"] = capability.Operation{ConnectorID: "nx-a", OperationName: "nexus_probe",
		HTTPMethod: "GET", PathTemplate: "/v1/line-availability/line", IsRetryable: true}
	inv := invocationUC.NewUsecase(h.conns, ops, h.ledger, h.creds, h.dlq, invocationUC.NewRateLimiter(),
		h.bt.srv.Client(), slog.New(slog.NewTextHandler(io.Discard, nil)),
		invocationUC.Options{DefaultTimeout: 5 * time.Second, MaxAttempts: 1,
			Decorators: map[string]invocationUC.RequestDecorator{bt.ProviderName: bt.NewInterpreter()}},
		func() string { return "inv-x" })
	if _, err := inv.Invoke(ctxFor(tenantA), invocationUC.Request{ConnectorID: "nx-a", Operation: "nexus_probe"}); err != nil {
		t.Fatal(err)
	}
	got := h.bt.calls(routeLine)[0]
	if got.Header.Get(trackingHeader) != "" || got.Header.Get(clientIDHeader) != "" {
		t.Errorf("a non-BT request carried BT headers: %v", got.Header)
	}
	if got.Header.Get("Authorization") != "Bearer nexus-key" {
		t.Errorf("auth = %q", got.Header.Get("Authorization"))
	}
}
