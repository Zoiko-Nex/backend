package btwholesale_test

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	deliveryhttp "zoikonex/integration-ecosystem/internal/delivery/http"
	"zoikonex/integration-ecosystem/internal/domain/capability"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	dominv "zoikonex/integration-ecosystem/internal/domain/invocation"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	credrepo "zoikonex/integration-ecosystem/internal/repository/credential"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
)

// Regression tests for the Stage 3 safety corrections: the raw invoke route
// cannot reach broadband writes or qualification; a write needs a real
// idempotency key store; apigw-client-id is taken only from its canonical
// stored form.

// ─── raw POST /v1/connectors/{id}/invoke ─────────────────────────────────────

// rawInvoke calls the real route handler, mounted on its real pattern.
func rawInvoke(t *testing.T, h *harness, connectorID, idemKey string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	handler := deliveryhttp.NewHTTPHandler(slog.New(slog.NewTextHandler(io.Discard, nil)),
		nil, nil, nil, h.invoker, nil, nil, nil, nil, nil, nil, nil, nil, "", nil, nil, nil, nil, nil, nil, nil, nil,
		deliveryhttp.CallbackConfig{})
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/connectors/{id}/invoke", handler.InvokeConnector)

	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/v1/connectors/"+connectorID+"/invoke", strings.NewReader(string(raw)))
	req = req.WithContext(ctxFor(tenantA))
	if idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

var rawRefused = []struct {
	operation string
	route     string
	payload   map[string]any
}{
	{"bt_geographic_address_create", routeRegister, map[string]any{"streetName": "Example Lane"}},
	{"bt_appointment_create", routeApptBook, map[string]any{"id": "TS001"}},
	{"bt_product_order_create", routeOrder, map[string]any{"externalId": "ZN-ORDER-1"}},
	{"bt_product_offering_qualification", routePOQ, map[string]any{"id": "POQ"}},
}

func assertRawRefused(t *testing.T, h *harness, label string) {
	t.Helper()
	for _, tc := range rawRefused {
		for _, key := range []string{"raw-key-" + label + "-" + tc.operation, ""} {
			rec := rawInvoke(t, h, "bt-a", key, map[string]any{"operation": tc.operation, "payload": tc.payload})
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "CANONICAL_GATEWAY_ONLY") {
				t.Errorf("%s %s key=%q: status %d body %s", label, tc.operation, key, rec.Code, rec.Body.String())
			}
		}
		if n := len(h.bt.calls(tc.route)); n != 0 {
			t.Errorf("%s %s: reached BT %d times", label, tc.operation, n)
		}
	}
	if h.bt.tokenCalls.Load() != 0 {
		t.Errorf("%s: a token was requested for a refused call", label)
	}
	// The refused key is released, and nothing is dead-lettered.
	if len(h.keys.claims) != 0 || len(h.dlq.items) != 0 {
		t.Errorf("%s: claims=%v dlq=%v", label, h.keys.claims, h.dlq.items)
	}
	// Each refusal is visible on the ledger.
	for _, r := range h.ledger.rows {
		if r.Outcome != dominv.OutcomeRejected {
			t.Errorf("%s: ledger row %s outcome %s, want REJECTED", label, r.OperationName, r.Outcome)
		}
	}
	if len(h.ledger.rows) != 2*len(rawRefused) {
		t.Errorf("%s: %d ledger rows, want %d", label, len(h.ledger.rows), 2*len(rawRefused))
	}
}

// Every operation is CERTIFIED: certifying a write, which an operator must do
// before enabling writes, does not open it to the raw route.
func TestRawInvokeRefusesBroadbandWritesAndQualificationWhenCertified(t *testing.T) {
	assertRawRefused(t, newHarness(t), "certified")
}

// Certification not required and the operations UNCERTIFIED, as with
// REQUIRE_CONNECTOR_CERTIFICATION=false: still refused, key or no key.
func TestRawInvokeRefusesBroadbandWritesWithCertificationDisabled(t *testing.T) {
	assertRawRefused(t, newHarness(t, uncertifiedMatrix()), "uncertified")
}

func TestRawInvokeStillServesBroadbandReads(t *testing.T) {
	for _, label := range []string{"certified", "uncertified"} {
		var h *harness
		if label == "certified" {
			h = newHarness(t)
		} else {
			h = newHarness(t, uncertifiedMatrix())
		}
		reads := []struct {
			body  map[string]any
			route string
		}{
			{map[string]any{"operation": "bt_geographic_address_search", "query": map[string]string{"postcode": "AB1 2CD"}}, routeSearch},
			{map[string]any{"operation": "bt_line_availability", "query": map[string]string{"nadKey": "A00000000001"}}, routeLine},
			{map[string]any{"operation": "bt_appointment_search_time_slot", "payload": map[string]any{"x": 1}}, routeApptSearch},
		}
		for _, r := range reads {
			rec := rawInvoke(t, h, "bt-a", "", r.body)
			if rec.Code != http.StatusOK {
				t.Errorf("%s %v: status %d body %s", label, r.body["operation"], rec.Code, rec.Body.String())
			}
			calls := h.bt.calls(r.route)
			if len(calls) != 1 || calls[0].Header.Get(trackingHeader) == "" {
				t.Errorf("%s %v: BT saw %d calls", label, r.body["operation"], len(calls))
			}
		}
	}
}

// The canonical gateway still dispatches the writes the raw route refuses.
func TestCanonicalGatewayStillDispatchesWrites(t *testing.T) {
	h := newHarness(t)
	if _, err := h.gateway.SubmitOrder(ctxFor(tenantA), orderRequest("k-canonical")); err != nil {
		t.Fatal(err)
	}
	if n := len(h.bt.calls(routeOrder)); n != 1 {
		t.Errorf("order sent %d times", n)
	}
}

// ─── idempotency key store ───────────────────────────────────────────────────

func TestWritesFailClosedWithoutAKeyStore(t *testing.T) {
	h := newHarness(t, withoutKeyStore())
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
	if n := len(h.bt.calls(routeOrder)) + len(h.bt.calls(routeRegister)); n != 0 {
		t.Errorf("%d untracked writes reached BT", n)
	}
	if h.bt.tokenCalls.Load() != 0 {
		t.Error("a token was requested for an untrackable write")
	}

	// Directly, as the canonical gateway would call: a supplied key without a
	// store to hold it is refused before anything is sent.
	res, err := h.invoker.Invoke(invocationUC.WithCanonicalDispatch(ctx), invocationUC.Request{
		ConnectorID: "bt-a", Operation: "bt_appointment_create", Body: []byte(`{}`), IdempotencyKey: "k3"})
	if !errors.Is(err, invocationUC.ErrIdempotencyStoreRequired) || res == nil || res.Outcome != dominv.OutcomeRejected {
		t.Errorf("direct write without a key store = %v %+v", err, res)
	}
	if n := len(h.bt.calls(routeApptBook)); n != 0 {
		t.Error("an untracked write reached BT")
	}

	// Reads do not need a key store.
	if _, err := h.gateway.SearchAddresses(ctx, &pc.AddressSearchRequest{Postcode: "AB1 2CD"}); err != nil {
		t.Errorf("address search: %v", err)
	}
}

func TestWritesFailClosedWithoutAKey(t *testing.T) {
	h := newHarness(t)
	_, err := h.invoker.Invoke(invocationUC.WithCanonicalDispatch(ctxFor(tenantA)), invocationUC.Request{
		ConnectorID: "bt-a", Operation: "bt_product_order_create", Body: []byte(`{}`)})
	if !errors.Is(err, invocationUC.ErrIdempotencyStoreRequired) {
		t.Errorf("keyless write = %v", err)
	}
	if len(h.bt.all()) != 0 {
		t.Error("a keyless write reached BT")
	}
}

// ─── apigw-client-id provenance, through the real credential resolver ────────

// resolveStored stores m as the dev credential backend holds it and resolves
// it with the production key mapping, then installs it on connector bt-a.
func resolveStored(t *testing.T, h *harness, m map[string]string) {
	t.Helper()
	blob, _ := json.Marshal(m)
	t.Setenv("ZX_CRED_VAULT_BT_A", string(blob))
	r, err := credrepo.New("", "", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, err := r.Resolve(ctxFor(tenantA), "vault/bt-a")
	if err != nil {
		t.Fatal(err)
	}
	h.creds.byPath["vault/bt-a"] = c
}

func TestOnboardingCreatedCredentialSendsTheClientID(t *testing.T) {
	h := newHarness(t)
	material := domcred.Material{ClientID: testClientID, ClientSecret: testClientSecret,
		TokenURL: h.bt.srv.URL + "/oauth/accesstoken", Value: testGatewayID, HeaderName: "apigw-client-id"}
	resolveStored(t, h, material.ToMap())
	if _, err := h.gateway.SubmitOrder(ctxFor(tenantA), orderRequest("k1")); err != nil {
		t.Fatal(err)
	}
	calls := h.bt.calls(routeOrder)
	if len(calls) != 1 || calls[0].Header.Get(clientIDHeader) != testGatewayID {
		t.Fatalf("order calls = %d", len(calls))
	}
}

func TestAliasOnlyOrMislabelledCredentialsAreNotSentAsTheClientID(t *testing.T) {
	cases := map[string]map[string]string{
		"secret alias":   {"secret": testClientSecret, "header_name": "apigw-client-id"},
		"token alias":    {"token": testGatewayID, "header_name": "apigw-client-id"},
		"api_key alias":  {"api_key": testGatewayID, "header": "apigw-client-id"},
		"no header name": {"value": testGatewayID},
		"wrong header":   {"value": testGatewayID, "header_name": "X-Api-Key"},
	}
	for name, extra := range cases {
		h := newHarness(t)
		m := map[string]string{"client_id": testClientID, "client_secret": testClientSecret,
			"token_url": h.bt.srv.URL + "/oauth/accesstoken"}
		for k, v := range extra {
			m[k] = v
		}
		resolveStored(t, h, m)
		_, err := h.gateway.SubmitOrder(ctxFor(tenantA), orderRequest("k1"))
		if canonicalCode(t, err) != pc.ErrCodeUnsupported {
			t.Errorf("%s: order = %v", name, err)
			continue
		}
		if n := len(h.bt.calls(routeOrder)); n != 0 {
			t.Errorf("%s: order sent", name)
		}
		for _, s := range []string{testClientSecret, testGatewayID} {
			if strings.Contains(err.Error(), s) {
				t.Errorf("%s: error echoes a secret: %v", name, err)
			}
			for _, r := range h.ledger.rows {
				if strings.Contains(r.ErrorSummary, s) {
					t.Errorf("%s: ledger echoes a secret: %s", name, r.ErrorSummary)
				}
			}
		}
		if len(h.keys.claims) != 0 {
			t.Errorf("%s: refused order left its key claimed", name)
		}
	}
}

// ─── capability-scoped protection ────────────────────────────────────────────

// addAlias registers a FIXED_BROADBAND connector for tenant A under a
// provider_name no interpreter knows, pointed at the same BT endpoints, with
// the catalogue's rows plus rows an operator might invent.
func addAlias(h *harness) {
	alias := btConnector("bt-alias", tenantA, h.bt.srv.URL)
	alias.ProviderName = "openreach-reseller-x"
	h.conns.rows = append(h.conns.rows, alias)
	h.creds.byPath["vault/bt-alias"] = h.creds.byPath["vault/bt-a"]
	for k, r := range seedMatrix("bt-alias").rows {
		h.ops.rows[k] = r
	}
	invented := map[string][2]string{
		"place_order":   {"POST", "/hubco/tmf/productOrderingManagement/v4/productOrder"},
		"book_engineer": {"POST", "/common/appointmentManagement/v4/appointment"},
		// Named like a read, pointed at the order endpoint.
		"bt_line_availability_v2": {"POST", "/hubco/tmf/productOrderingManagement/v4/productOrder"},
	}
	for name, mp := range invented {
		h.ops.rows["bt-alias|"+name] = capability.Operation{ConnectorID: "bt-alias", OperationName: name,
			HTTPMethod: mp[0], PathTemplate: mp[1], CertificationStatus: capability.CertCertified}
	}
}

func TestAliasedBroadbandConnectorCannotBypassTheGateway(t *testing.T) {
	for _, label := range []string{"certified", "uncertified"} {
		var h *harness
		if label == "certified" {
			h = newHarness(t)
		} else {
			h = newHarness(t, uncertifiedMatrix())
		}
		addAlias(h)
		ops := []string{"bt_geographic_address_create", "bt_appointment_create", "bt_product_order_create",
			"bt_product_offering_qualification", "place_order", "book_engineer", "bt_line_availability_v2"}
		for _, op := range ops {
			for _, key := range []string{"alias-key-" + label + "-" + op, ""} {
				rec := rawInvoke(t, h, "bt-alias", key, map[string]any{"operation": op, "payload": map[string]any{"x": 1}})
				if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "CANONICAL_GATEWAY_ONLY") {
					t.Errorf("%s alias %s key=%q: status %d body %s", label, op, key, rec.Code, rec.Body.String())
				}
			}
		}
		for _, route := range []string{routeRegister, routeApptBook, routeOrder, routePOQ} {
			if n := len(h.bt.calls(route)); n != 0 {
				t.Errorf("%s: %s reached BT %d times through the alias", label, route, n)
			}
		}
		if h.bt.tokenCalls.Load() != 0 || len(h.keys.claims) != 0 || len(h.dlq.items) != 0 {
			t.Errorf("%s: tokens=%d claims=%v dlq=%v", label, h.bt.tokenCalls.Load(), h.keys.claims, h.dlq.items)
		}

		// The catalogue's reads stay invocable through the alias.
		for _, r := range []struct {
			body  map[string]any
			route string
		}{
			{map[string]any{"operation": "bt_geographic_address_search", "query": map[string]string{"postcode": "AB1 2CD"}}, routeSearch},
			{map[string]any{"operation": "bt_appointment_search_time_slot", "payload": map[string]any{"x": 1}}, routeApptSearch},
		} {
			if rec := rawInvoke(t, h, "bt-alias", "", r.body); rec.Code != http.StatusOK {
				t.Errorf("%s alias read %v: status %d body %s", label, r.body["operation"], rec.Code, rec.Body.String())
			}
			if len(h.bt.calls(r.route)) != 1 {
				t.Errorf("%s alias read %v did not reach BT", label, r.body["operation"])
			}
		}
	}
}

// A row named like a read on the BT connector itself, pointed at a write
// endpoint, is reserved too.
func TestMisnamedReadRowIsReserved(t *testing.T) {
	h := newHarness(t)
	h.ops.rows["bt-a|bt_line_availability"] = capability.Operation{ConnectorID: "bt-a", OperationName: "bt_line_availability",
		HTTPMethod: "POST", PathTemplate: "/hubco/tmf/productOrderingManagement/v4/productOrder", CertificationStatus: capability.CertCertified}
	rec := rawInvoke(t, h, "bt-a", "", map[string]any{"operation": "bt_line_availability", "payload": map[string]any{"x": 1}})
	if rec.Code != http.StatusForbidden || len(h.bt.calls(routeOrder)) != 0 {
		t.Errorf("status %d, order calls %d", rec.Code, len(h.bt.calls(routeOrder)))
	}
}

// With no capability policy configured, a FIXED_BROADBAND connector under an
// alias has every operation reserved: fail closed. Other connector types are
// unaffected.
func TestBroadbandFailsClosedWithoutACapabilityPolicy(t *testing.T) {
	h := newHarness(t)
	addAlias(h)
	inv := invocationUC.NewUsecase(h.conns, h.ops, h.ledger, h.creds, h.dlq, invocationUC.NewRateLimiter(),
		h.bt.srv.Client(), slog.New(slog.NewTextHandler(io.Discard, nil)),
		invocationUC.Options{MaxAttempts: 1, Keys: h.keys}, func() string { return "inv-np" })
	for _, op := range []string{"bt_product_order_create", "bt_geographic_address_search"} {
		_, err := inv.Invoke(ctxFor(tenantA), invocationUC.Request{ConnectorID: "bt-alias", Operation: op, IdempotencyKey: "k-" + op})
		if !errors.Is(err, invocationUC.ErrCanonicalGatewayOnly) {
			t.Errorf("%s without a policy = %v", op, err)
		}
	}
	if len(h.bt.all()) != 0 {
		t.Error("an unpoliced broadband call reached BT")
	}
}
