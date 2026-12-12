package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"zoikonex/integration-ecosystem/internal/adapter/nexus"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	domgr "zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/outbox"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
	connUC "zoikonex/integration-ecosystem/internal/usecase/connector"
	guardrailUC "zoikonex/integration-ecosystem/internal/usecase/guardrail"
	referencedata "zoikonex/integration-ecosystem/reference-data"
)

// The shipped Nexus documents must survive exactly the path ApplyReferenceData
// takes: strict decoding, then the validation the result-code import and the
// rate-policy usecase apply. A document that fails here would fail for every
// operator who presses "Load defaults", so it fails the build instead.
func TestShippedNexusReferenceDataPassesTheApplyPath(t *testing.T) {
	docs, ok := referencedata.For(nexus.NormalizeProviderName("Nexus"))
	if !ok {
		t.Fatal("no reference data shipped for nexus")
	}

	var codes resultCodeDocument
	if err := decodeStrict(docs.ResultCodes, &codes); err != nil {
		t.Fatalf("result-codes.json does not decode strictly: %v", err)
	}
	req := codes.importRequest("c1", "tester")
	if len(req.Entries) == 0 {
		t.Fatal("no result codes in the shipped document")
	}
	for i := range req.Entries {
		req.Entries[i].IsActive = true
	}
	if err := resultcode.ValidateBatch(req.Entries); err != nil {
		t.Fatalf("the import would refuse the shipped result codes: %v", err)
	}
	for _, e := range req.Entries {
		if e.SourceDocument == "" || e.SourceVersion == "" {
			t.Fatalf("row %s has no provenance after the document's was applied", e.Code)
		}
	}

	var policies struct {
		RatePolicies []domgr.RatePolicy `json:"rate_policies"`
	}
	if err := decodeStrict(docs.RatePolicies, &policies); err != nil {
		t.Fatalf("rate-policies.json does not decode strictly: %v", err)
	}
	if len(policies.RatePolicies) == 0 {
		t.Fatal("no rate policies in the shipped document")
	}
	for i := range policies.RatePolicies {
		if err := policies.RatePolicies[i].Validate(); err != nil {
			t.Fatalf("rate policy %q would be refused: %v", policies.RatePolicies[i].PolicyName, err)
		}
	}
}

func TestDecodeStrictRefusesUnknownFieldsButAllowsComment(t *testing.T) {
	var into struct {
		A int `json:"a"`
	}
	if err := decodeStrict([]byte(`{"$comment":"for people","a":1}`), &into); err != nil || into.A != 1 {
		t.Fatalf("a $comment must be ignored: err=%v a=%d", err, into.A)
	}
	if err := decodeStrict([]byte(`{"a":1,"typo":2}`), &into); err == nil {
		t.Fatal("an unknown field must be refused, so a renamed key cannot be silently dropped")
	}
}

func TestImportRequestDoesNotMutateTheDocument(t *testing.T) {
	doc := resultCodeDocument{SourceDocument: "d", SourceVersion: "v", ResultCodes: []resultcode.Entry{{Code: "X"}}}
	_ = doc.importRequest("c1", "a")
	if doc.ResultCodes[0].SourceDocument != "" {
		t.Fatal("importRequest must copy rows, not fill provenance into the caller's document")
	}
}

// ─── Handler behaviour ───────────────────────────────────────────────────────

type oneConnector struct {
	connUC.ConnectorUsecase
	c *connector.Connector
}

func (o oneConnector) GetConnector(context.Context, string) (*connector.Connector, error) {
	return o.c, nil
}

// memRates is the rate-policy store as the usecase sees it.
type memRates struct {
	active  []domgr.RatePolicy
	upserts int
	fail    error
}

func (m *memRates) List(context.Context, string) ([]domgr.RatePolicy, error) { return m.active, nil }
func (m *memRates) Upsert(_ context.Context, _, _ string, p domgr.RatePolicy) (*domgr.RatePolicy, error) {
	if m.fail != nil {
		return nil, m.fail
	}
	m.upserts++
	m.active = append(m.active, p)
	return &p, nil
}
func (m *memRates) Remove(context.Context, string, string, string) error { return nil }

type noTx struct{}

func (noTx) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

type discardOutbox struct{}

func (discardOutbox) Create(context.Context, *outbox.Outbox) error             { return nil }
func (discardOutbox) GetPending(context.Context, int) ([]outbox.Outbox, error) { return nil, nil }
func (discardOutbox) MarkProcessed(context.Context, string) error              { return nil }

const refConnectorID = "6f1c2c1e-6c55-4d7e-9a43-6a4c1b9e0a11"

func applyHandler(provider string, rates *memRates) (*HTTPHandler, *recordingCodes) {
	codes := &recordingCodes{}
	var c *connector.Connector
	if provider != "" {
		c = &connector.Connector{ConnectorID: refConnectorID, ProviderName: provider}
	}
	return &HTTPHandler{
		resultCodes:      codes,
		guardrails:       guardrailUC.NewUsecase(nil, rates, nil, nil, discardOutbox{}, noTx{}),
		connectorUsecase: oneConnector{c: c},
		logger:           slog.New(slog.NewTextHandler(io.Discard, nil)),
	}, codes
}

func callApply(h http.Handler) (*httptest.ResponseRecorder, map[string]any) {
	req := httptest.NewRequest(http.MethodPost, "/v1/connectors/"+refConnectorID+"/reference-data/apply", nil)
	req.SetPathValue("id", refConnectorID)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec, body
}

func TestApplyReferenceDataAppliesBothThenSkipsUnchanged(t *testing.T) {
	rates := &memRates{}
	h, codes := applyHandler("Nexus", rates)

	rec, body := callApply(http.HandlerFunc(h.ApplyReferenceData))
	if rec.Code != http.StatusOK || body["status"] != "APPLIED" {
		t.Fatalf("first apply: %d %v", rec.Code, body)
	}
	if len(codes.imported) == 0 || rates.upserts == 0 {
		t.Fatalf("both documents must land: codes=%d policies=%d", len(codes.imported), rates.upserts)
	}

	first := rates.upserts
	rec, body = callApply(http.HandlerFunc(h.ApplyReferenceData))
	if rec.Code != http.StatusOK {
		t.Fatalf("second apply: %d %v", rec.Code, body)
	}
	if rates.upserts != first {
		t.Fatalf("an unchanged policy must not be re-versioned: %d upserts after re-apply, want %d", rates.upserts, first)
	}
	if rp, _ := body["rate_policies"].(map[string]any); rp["unchanged"] != float64(first) || rp["set"] != float64(0) {
		t.Fatalf("re-apply should report every policy unchanged, got %v", rp)
	}
}

func TestApplyReferenceDataPartialFailureCarriesItsCause(t *testing.T) {
	cases := []struct {
		name      string
		fail      error
		status    int
		retrySafe bool
	}{
		{"connector gone", domgr.ErrConnectorAbsent, http.StatusNotFound, false},
		{"policy refused", domgr.ErrInvalidPolicy, http.StatusUnprocessableEntity, false},
		{"database", errors.New("connection reset"), http.StatusInternalServerError, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := applyHandler("nexus", &memRates{fail: tc.fail})
			rec, body := callApply(http.HandlerFunc(h.ApplyReferenceData))
			if rec.Code != tc.status || body["status"] != "PARTIAL" || body["retry_safe"] != tc.retrySafe {
				t.Fatalf("got %d %v; want %d PARTIAL retry_safe=%v", rec.Code, body, tc.status, tc.retrySafe)
			}
			if rec.Code < 300 {
				t.Fatal("a partial apply must not answer 2xx")
			}
			if body["source_version"] == "" || body["result_codes"] == nil {
				t.Fatalf("the answer must say which document's codes landed: %v", body)
			}
		})
	}
}

func TestApplyReferenceDataRefusals(t *testing.T) {
	h, _ := applyHandler("", &memRates{})
	if rec, _ := callApply(http.HandlerFunc(h.ApplyReferenceData)); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown connector: %d, want 404", rec.Code)
	}
	h, codes := applyHandler("transatel", &memRates{})
	rec, body := callApply(http.HandlerFunc(h.ApplyReferenceData))
	if rec.Code != http.StatusUnprocessableEntity || body["code"] != "NO_REFERENCE_DATA" {
		t.Fatalf("provider without data: %d %v", rec.Code, body)
	}
	if len(codes.imported) != 0 {
		t.Fatal("nothing may be imported for a provider with no shipped data")
	}
}

func TestApplyReferenceDataRouteNeedsBothScopes(t *testing.T) {
	h, _ := applyHandler("nexus", &memRates{})
	route := RequireScope("integration:connector:write")(RequireScope("integration:mapping:write")(http.HandlerFunc(h.ApplyReferenceData)))
	for _, tc := range []struct {
		roles []string
		want  int
	}{
		{[]string{"integration:mapping:write"}, http.StatusForbidden},
		{[]string{"integration:connector:write"}, http.StatusForbidden},
		{[]string{"integration:mapping:write", "integration:connector:write"}, http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		req.SetPathValue("id", refConnectorID)
		req = req.WithContext(context.WithValue(req.Context(), claimsCtxKey, &JWTClaims{Sub: "svc", Roles: tc.roles}))
		rec := httptest.NewRecorder()
		route.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("roles %v: %d, want %d", tc.roles, rec.Code, tc.want)
		}
	}
}
