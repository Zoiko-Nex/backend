package http

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/idempotency"

	"zoikonex/integration-ecosystem/internal/config"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	providergatewayUC "zoikonex/integration-ecosystem/internal/usecase/providergateway"
)

// HTTP tests for the canonical FIXED_BROADBAND reads (issue #69). The gateway is
// faked; what is under test is the wire: decoding, the status mapping, the
// tenant and brand coming only from the authenticated context, the scope, and
// that nothing but the two reads is routed.
//
// All addresses and Openreach keys below are synthetic.

const (
	bbPostcode = "ZZ9 9ZZ"
	bbNAD      = "A00000000001"
	bbDistrict = "ZZ"
	bbUPRN     = "999999999999"
)

// fakeBroadbandGateway serves both ports: Usecase through the embedded fake,
// and Broadband here. Only the two routed reads are expected to be called.
type fakeBroadbandGateway struct {
	fakeProviderGateway
	result      *providergatewayUC.Result
	err         error
	calls       []string
	gotTenant   string
	gotBrand    string
	gotSearch   *pc.AddressSearchRequest
	gotAvailReq *pc.LineAvailabilityRequest
}

func (f *fakeBroadbandGateway) record(ctx context.Context, op string) {
	f.calls = append(f.calls, op)
	f.gotTenant, f.gotBrand = postgres.GetTenantID(ctx), postgres.GetBrandID(ctx)
}

func (f *fakeBroadbandGateway) SearchAddresses(ctx context.Context, req *pc.AddressSearchRequest) (*providergatewayUC.Result, error) {
	f.record(ctx, "SearchAddresses")
	f.gotSearch = req
	return f.result, f.err
}
func (f *fakeBroadbandGateway) CheckLineAvailability(ctx context.Context, req *pc.LineAvailabilityRequest) (*providergatewayUC.Result, error) {
	f.record(ctx, "CheckLineAvailability")
	f.gotAvailReq = req
	return f.result, f.err
}
func (f *fakeBroadbandGateway) QualifyOffering(ctx context.Context, _ *pc.OfferingQualifyRequest) (*providergatewayUC.Result, error) {
	f.record(ctx, "QualifyOffering")
	return nil, pc.NewError(pc.ErrCodeUnsupported, "not routed", "", "")
}
func (f *fakeBroadbandGateway) SearchAppointments(ctx context.Context, _ *pc.AppointmentSearchRequest) (*providergatewayUC.Result, error) {
	f.record(ctx, "SearchAppointments")
	return nil, pc.NewError(pc.ErrCodeUnsupported, "not routed", "", "")
}
func (f *fakeBroadbandGateway) RegisterAddress(ctx context.Context, _ *pc.AddressRegisterRequest) (*providergatewayUC.Result, error) {
	f.record(ctx, "RegisterAddress")
	return nil, pc.NewError(pc.ErrCodeUnsupported, "not routed", "", "")
}
func (f *fakeBroadbandGateway) BookAppointment(ctx context.Context, _ *pc.AppointmentBookRequest) (*providergatewayUC.Result, error) {
	f.record(ctx, "BookAppointment")
	return nil, pc.NewError(pc.ErrCodeUnsupported, "not routed", "", "")
}
func (f *fakeBroadbandGateway) SubmitOrder(ctx context.Context, _ *pc.OrderSubmitRequest) (*providergatewayUC.Result, error) {
	f.record(ctx, "SubmitOrder")
	return nil, pc.NewError(pc.ErrCodeUnsupported, "not routed", "", "")
}

var _ providergatewayUC.Broadband = (*fakeBroadbandGateway)(nil)

func bbMeta(resp any) *providergatewayUC.Result {
	return &providergatewayUC.Result{
		Response: resp, Provider: "bt-wholesale", ProviderAPIVersion: "v1",
		ContractVersion: pc.ContractVersion, InvocationID: "inv_bb_1", Attempts: 1, DurationMs: 20,
	}
}

func addressSearchResult() *providergatewayUC.Result {
	return bbMeta(&pc.AddressSearchResponse{Candidates: []pc.AddressCandidate{{
		OpenreachAddress:  pc.OpenreachAddressRef{NADID: bbNAD, DistrictCode: bbDistrict, UPRN: bbUPRN},
		Address:           pc.PostalAddress{BuildingNumber: "1", StreetName: "Synthetic Street", PostTown: "Testtown", Postcode: bbPostcode},
		PremisesType:      "RESIDENTIAL",
		TechnologyMarkers: []pc.AccessTechnology{pc.AccessFTTP},
	}}})
}

func lineAvailabilityResult() *providergatewayUC.Result {
	return bbMeta(&pc.LineAvailabilityResponse{
		OpenreachAddress: pc.OpenreachAddressRef{NADID: bbNAD, DistrictCode: bbDistrict},
		Technologies: []pc.TechnologyAvailability{
			{Technology: pc.AccessFTTP, Available: pc.CapableYes},
			{Technology: pc.AccessSOGEA, Available: pc.CapableUnknown},
		},
	})
}

const (
	bbSearchBody = `{"postcode":"` + bbPostcode + `","include_technology_markers":true}`
	bbAvailBody  = `{"openreach_address":{"nad_id":"` + bbNAD + `","district_code":"` + bbDistrict + `","uprn":"` + bbUPRN + `"}}`
)

func bbHandler(gw providergatewayUC.Usecase) *HTTPHandler { return provHandler(gw) }

// bbCode is the envelope's code alone (bodyCode, beside the tenant tests,
// returns code and message together).
func bbCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var env struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("response is not a JSON envelope: %v", err)
	}
	return env.Code
}

func bbPost(t *testing.T, h http.HandlerFunc, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	ctx := context.WithValue(req.Context(), postgres.TenantIDKey, "tenant-a")
	ctx = context.WithValue(ctx, postgres.BrandIDKey, "brand-a")
	rec := httptest.NewRecorder()
	h(rec, req.WithContext(ctx))
	return rec
}

func TestBroadbandAddressSearchReturnsTheCanonicalAnswer(t *testing.T) {
	gw := &fakeBroadbandGateway{result: addressSearchResult()}
	rec := bbPost(t, bbHandler(gw).SearchBroadbandAddresses, "/v1/providers/broadband/addresses/search", bbSearchBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if gw.gotSearch == nil || gw.gotSearch.Postcode != bbPostcode || !gw.gotSearch.IncludeTechnologyMarkers {
		t.Fatalf("request not passed through: %+v", gw.gotSearch)
	}
	if gw.gotTenant != "tenant-a" || gw.gotBrand != "brand-a" {
		t.Fatalf("gateway saw %q/%q; tenant and brand must come from the context", gw.gotTenant, gw.gotBrand)
	}
	var out struct {
		Response struct {
			Candidates []struct {
				OpenreachAddress  map[string]string `json:"openreach_address"`
				Address           map[string]string `json:"address"`
				TechnologyMarkers []string          `json:"technology_markers"`
			} `json:"candidates"`
		} `json:"response"`
		ContractVersion string `json:"contract_version"`
		InvocationID    string `json:"invocation_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Response.Candidates) != 1 {
		t.Fatalf("candidates = %s", rec.Body)
	}
	c := out.Response.Candidates[0]
	if c.OpenreachAddress["nad_id"] != bbNAD || c.OpenreachAddress["district_code"] != bbDistrict ||
		c.Address["postcode"] != bbPostcode || len(c.TechnologyMarkers) != 1 || c.TechnologyMarkers[0] != "FTTP" {
		t.Fatalf("candidate = %+v", c)
	}
	if out.ContractVersion != pc.ContractVersion || out.InvocationID != "inv_bb_1" {
		t.Fatalf("provenance missing: %s", rec.Body)
	}
}

func TestBroadbandLineAvailabilityReturnsTheCanonicalAnswer(t *testing.T) {
	gw := &fakeBroadbandGateway{result: lineAvailabilityResult()}
	rec := bbPost(t, bbHandler(gw).CheckBroadbandLineAvailability, "/v1/providers/broadband/lines/availability", bbAvailBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if gw.gotAvailReq == nil || gw.gotAvailReq.OpenreachAddress.NADID != bbNAD ||
		gw.gotAvailReq.OpenreachAddress.DistrictCode != bbDistrict || gw.gotAvailReq.OpenreachAddress.UPRN != bbUPRN {
		t.Fatalf("request not passed through: %+v", gw.gotAvailReq)
	}
	if gw.gotTenant != "tenant-a" || gw.gotBrand != "brand-a" {
		t.Fatalf("gateway saw %q/%q", gw.gotTenant, gw.gotBrand)
	}
	body := rec.Body.String()
	for _, want := range []string{`"technology":"FTTP","available":"YES"`, `"technology":"SOGEA","available":"UNKNOWN"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in %s", want, body)
		}
	}
}

// An empty answer is an empty list, not null.
func TestBroadbandEmptyAnswersAreEmptyLists(t *testing.T) {
	gw := &fakeBroadbandGateway{result: bbMeta(&pc.AddressSearchResponse{})}
	rec := bbPost(t, bbHandler(gw).SearchBroadbandAddresses, "/v1/providers/broadband/addresses/search", bbSearchBody)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"candidates":[]`) {
		t.Fatalf("address search: %d %s", rec.Code, rec.Body)
	}
	gw = &fakeBroadbandGateway{result: bbMeta(&pc.LineAvailabilityResponse{})}
	rec = bbPost(t, bbHandler(gw).CheckBroadbandLineAvailability, "/v1/providers/broadband/lines/availability", bbAvailBody)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"technologies":[]`) {
		t.Fatalf("line availability: %d %s", rec.Code, rec.Body)
	}
}

// A response of the wrong canonical type is a gateway defect, reported as
// UNMAPPED (502), never passed through.
func TestBroadbandWrongResponseTypeIsUnmapped(t *testing.T) {
	gw := &fakeBroadbandGateway{result: bbMeta(&pc.LineAvailabilityResponse{})}
	rec := bbPost(t, bbHandler(gw).SearchBroadbandAddresses, "/v1/providers/broadband/addresses/search", bbSearchBody)
	if rec.Code != http.StatusBadGateway || bbCode(t, rec) != string(pc.ErrCodeUnmapped) {
		t.Fatalf("address search: %d %s", rec.Code, rec.Body)
	}
	gw = &fakeBroadbandGateway{result: bbMeta(nil)}
	rec = bbPost(t, bbHandler(gw).CheckBroadbandLineAvailability, "/v1/providers/broadband/lines/availability", bbAvailBody)
	if rec.Code != http.StatusBadGateway || bbCode(t, rec) != string(pc.ErrCodeUnmapped) {
		t.Fatalf("line availability: %d %s", rec.Code, rec.Body)
	}
}

// A gateway that answers with neither a result nor an error is a defect:
// 502 UNMAPPED_PROVIDER_ERROR, not a panic.
func TestBroadbandNilGatewayResultIsUnmapped(t *testing.T) {
	gw := &fakeBroadbandGateway{} // result and err both nil
	h := bbHandler(gw)
	for _, tc := range []struct {
		path string
		fn   http.HandlerFunc
		body string
	}{
		{"/v1/providers/broadband/addresses/search", h.SearchBroadbandAddresses, bbSearchBody},
		{"/v1/providers/broadband/lines/availability", h.CheckBroadbandLineAvailability, bbAvailBody},
	} {
		rec := bbPost(t, tc.fn, tc.path, tc.body)
		if rec.Code != http.StatusBadGateway || bbCode(t, rec) != string(pc.ErrCodeUnmapped) {
			t.Errorf("%s: %d %s, want 502 %s", tc.path, rec.Code, rec.Body, pc.ErrCodeUnmapped)
		}
	}
	if len(gw.calls) != 2 {
		t.Fatalf("gateway calls = %v, want one per endpoint", gw.calls)
	}
}

func TestBroadbandMalformedOrOversizedBodyIs400BeforeTheGateway(t *testing.T) {
	oversized := `{"postcode":"` + strings.Repeat("Z", maxInvokeBody+1) + `"}`
	for _, body := range []string{`{`, `not json`, ``, oversized} {
		gw := &fakeBroadbandGateway{result: addressSearchResult()}
		h := bbHandler(gw)
		for path, fn := range map[string]http.HandlerFunc{
			"/v1/providers/broadband/addresses/search":   h.SearchBroadbandAddresses,
			"/v1/providers/broadband/lines/availability": h.CheckBroadbandLineAvailability,
		} {
			rec := bbPost(t, fn, path, body)
			if rec.Code != http.StatusBadRequest || bbCode(t, rec) != "INVALID_INPUT" {
				t.Errorf("%s body len %d: %d %s", path, len(body), rec.Code, rec.Body.String()[:min(200, rec.Body.Len())])
			}
		}
		if len(gw.calls) != 0 {
			t.Errorf("a malformed body reached the gateway: %v", gw.calls)
		}
	}
}

func TestBroadbandErrorMapping(t *testing.T) {
	cases := []struct {
		code pc.ErrorCode
		want int
	}{
		{pc.ErrCodeInvalidRequest, http.StatusBadRequest},
		{pc.ErrCodeNotFound, http.StatusNotFound},
		{pc.ErrCodeRateLimited, http.StatusTooManyRequests},
		{pc.ErrCodeAuthentication, http.StatusBadGateway},
		{pc.ErrCodeUnsupported, http.StatusNotImplemented},
		{pc.ErrCodeProviderUnavailable, http.StatusBadGateway},
		{pc.ErrCodeUnmapped, http.StatusBadGateway},
	}
	for _, c := range cases {
		gw := &fakeBroadbandGateway{err: pc.NewError(c.code, "synthetic", "", "")}
		h := bbHandler(gw)
		for path, fn := range map[string]http.HandlerFunc{
			"/v1/providers/broadband/addresses/search":   h.SearchBroadbandAddresses,
			"/v1/providers/broadband/lines/availability": h.CheckBroadbandLineAvailability,
		} {
			body := bbSearchBody
			if strings.Contains(path, "lines") {
				body = bbAvailBody
			}
			rec := bbPost(t, fn, path, body)
			if rec.Code != c.want || bbCode(t, rec) != string(c.code) {
				t.Errorf("%s %s: %d %s, want %d", path, c.code, rec.Code, rec.Body, c.want)
			}
		}
	}
}

// The override is 404 for NOT_FOUND only; every other code keeps the shared
// default.
func TestBroadbandStatusOverridesOnlyNotFound(t *testing.T) {
	if s, ok := broadbandStatus(pc.ErrCodeNotFound); !ok || s != http.StatusNotFound {
		t.Fatalf("NOT_FOUND = %d %v", s, ok)
	}
	for _, code := range []pc.ErrorCode{pc.ErrCodeDeclined, pc.ErrCodeInvalidRequest, pc.ErrCodeOutcomeUnknown,
		pc.ErrCodeUnsupported, pc.ErrCodeRateLimited, pc.ErrCodeAuthentication} {
		if _, ok := broadbandStatus(code); ok {
			t.Errorf("%s is overridden", code)
		}
	}
}

// A validation refusal from the real contract reaches the caller as 400 without
// echoing the address it was given.
func TestBroadbandValidationErrorsDoNotEchoTheAddress(t *testing.T) {
	req := &pc.LineAvailabilityRequest{OpenreachAddress: pc.OpenreachAddressRef{NADID: bbNAD, DistrictCode: "Z9", UPRN: bbUPRN}}
	gw := &fakeBroadbandGateway{err: req.Validate()}
	rec := bbPost(t, bbHandler(gw).CheckBroadbandLineAvailability, "/v1/providers/broadband/lines/availability",
		`{"openreach_address":{"nad_id":"`+bbNAD+`","district_code":"Z9","uprn":"`+bbUPRN+`"}}`)
	if rec.Code != http.StatusBadRequest || bbCode(t, rec) != string(pc.ErrCodeInvalidRequest) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	for _, v := range []string{bbNAD, bbUPRN, "Z9"} {
		if strings.Contains(rec.Body.String(), v) {
			t.Errorf("error echoes %q: %s", v, rec.Body)
		}
	}
}

func TestBroadbandRoutesWithoutGatewayAre503(t *testing.T) {
	h := provHandler(nil)
	h.providerGateway = nil
	for _, fn := range []http.HandlerFunc{h.SearchBroadbandAddresses, h.CheckBroadbandLineAvailability} {
		if rec := bbPost(t, fn, "/v1/providers/broadband/addresses/search", bbSearchBody); rec.Code != http.StatusServiceUnavailable ||
			bbCode(t, rec) != "GATEWAY_NOT_CONFIGURED" {
			t.Errorf("nil gateway: %d %s", rec.Code, rec.Body)
		}
	}
}

// A gateway without the broadband port is a wiring fault: 503, never a call.
func TestBroadbandRoutesOnAGatewayWithoutTheBroadbandPortAre503(t *testing.T) {
	h := provHandler(&fakeProviderGateway{})
	for _, fn := range []http.HandlerFunc{h.SearchBroadbandAddresses, h.CheckBroadbandLineAvailability} {
		if rec := bbPost(t, fn, "/v1/providers/broadband/addresses/search", bbSearchBody); rec.Code != http.StatusServiceUnavailable ||
			bbCode(t, rec) != "GATEWAY_NOT_CONFIGURED" {
			t.Errorf("usecase-only gateway: %d %s", rec.Code, rec.Body)
		}
	}
}

// ─── Through the real router ─────────────────────────────────────────────────

func bbServer(t *testing.T, gw providergatewayUC.Usecase) (*HTTPServer, *JWTVerifier) {
	t.Helper()
	v := isoVerifier(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := NewHTTPServer(config.Config{HTTPAddr: ":0"}, logger,
		&HTTPHandler{logger: logger, providerGateway: gw}, v, idempotency.NewMemoryStore(time.Hour),
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	return srv, v
}

func bbServe(srv *HTTPServer, token, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec, req)
	return rec
}

func TestBroadbandRoutesRequireTheProviderInvokeScope(t *testing.T) {
	gw := &fakeBroadbandGateway{result: addressSearchResult()}
	srv, v := bbServer(t, gw)
	for _, tc := range []struct {
		name  string
		token string
	}{
		{"no scope", isoToken(t, v)},
		{"connector invoke (raw passthrough) only", isoToken(t, v, "integration:connector:invoke")},
		{"connector write only", isoToken(t, v, "integration:connector:write")},
		{"tenant-issued platform role", isoToken(t, v, "role_platform_admin", "Platform Owner")},
	} {
		for _, path := range []string{"/v1/providers/broadband/addresses/search", "/v1/providers/broadband/lines/availability"} {
			rec := bbServe(srv, tc.token, path, bbSearchBody, nil)
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "INSUFFICIENT_SCOPE") {
				t.Errorf("%s %s: %d %s, want 403 INSUFFICIENT_SCOPE", tc.name, path, rec.Code, rec.Body)
			}
		}
	}
	if len(gw.calls) != 0 {
		t.Fatalf("refused requests reached the gateway: %v", gw.calls)
	}

	// Unauthenticated: refused before scope.
	req := httptest.NewRequest(http.MethodPost, "/v1/providers/broadband/addresses/search", strings.NewReader(bbSearchBody))
	rec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d %s", rec.Code, rec.Body)
	}
	if len(gw.calls) != 0 {
		t.Fatalf("an unauthenticated request reached the gateway: %v", gw.calls)
	}
}

// With the scope, the routes serve without an Idempotency-Key, and the gateway
// sees the token's tenant and brand, whatever the body or an ordinary caller's
// headers name.
func TestBroadbandRoutesUseTheTokensTenantAndBrandOnly(t *testing.T) {
	for _, tc := range []struct {
		path   string
		body   string
		result *providergatewayUC.Result
	}{
		{"/v1/providers/broadband/addresses/search",
			`{"postcode":"` + bbPostcode + `","tenant_id":"` + isoOtherTenant + `","brand_id":"` + isoOtherBrand + `"}`,
			addressSearchResult()},
		{"/v1/providers/broadband/lines/availability",
			`{"tenant_id":"` + isoOtherTenant + `","brand_id":"` + isoOtherBrand + `","openreach_address":{"nad_id":"` + bbNAD + `","district_code":"` + bbDistrict + `"}}`,
			lineAvailabilityResult()},
	} {
		for _, token := range []string{"integration:provider:invoke", "role_tenant_admin"} {
			gw := &fakeBroadbandGateway{result: tc.result}
			srv, v := bbServer(t, gw)
			rec := bbServe(srv, isoToken(t, v, token), tc.path, tc.body,
				map[string]string{"X-Tenant-ID": isoOtherTenant, "X-Brand-ID": isoOtherBrand})
			if rec.Code != http.StatusOK {
				t.Fatalf("%s as %s: %d %s", tc.path, token, rec.Code, rec.Body)
			}
			if gw.gotTenant != isoTokenTenant || gw.gotBrand != isoTokenBrand {
				t.Fatalf("%s as %s: gateway saw %s/%s, want the token's %s/%s",
					tc.path, token, gw.gotTenant, gw.gotBrand, isoTokenTenant, isoTokenBrand)
			}
		}
	}
}

// Only the two reads are routed. Appointment search, qualification and the
// writes have no route, and nothing reaches the broadband port for them.
func TestOnlyTheBroadbandReadsAreRouted(t *testing.T) {
	gw := &fakeBroadbandGateway{result: addressSearchResult()}
	srv, v := bbServer(t, gw)
	token := isoTokenAs(t, v, true, "role_platform_admin")
	for _, path := range []string{
		"/v1/providers/broadband/appointments/search",
		"/v1/providers/broadband/appointments",
		"/v1/providers/broadband/appointments/book",
		"/v1/providers/broadband/addresses",
		"/v1/providers/broadband/addresses/register",
		"/v1/providers/broadband/offerings/qualify",
		"/v1/providers/broadband/orders",
		"/v1/providers/broadband/orders/submit",
		"/v1/providers/broadband/orders/status",
		"/v1/providers/broadband/service-tests",
		"/v1/providers/broadband/callbacks",
	} {
		rec := bbServe(srv, token, path, `{}`, map[string]string{"Idempotency-Key": "synthetic-key-1"})
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s: %d %s, want no route", path, rec.Code, rec.Body)
		}
	}
	// The routed reads answer GET with no route either: they are POST only.
	for _, path := range []string{"/v1/providers/broadband/addresses/search", "/v1/providers/broadband/lines/availability"} {
		req := httptest.NewRequest(http.MethodGet, path+"?postcode=ZZ99ZZ", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.server.Handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET %s: %d, want no route", path, rec.Code)
		}
	}
	if len(gw.calls) != 0 {
		t.Fatalf("an unrouted path reached the broadband port: %v", gw.calls)
	}
}
