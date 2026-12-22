package http

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/idempotency"

	"zoikonex/order-management-provisioning/internal/domain/outbox"
	dom "zoikonex/order-management-provisioning/internal/domain/stockcount"
	ucstockcount "zoikonex/order-management-provisioning/internal/usecase/stockcount"
)

// stockCountRepoSpy keeps counts in memory and records the scope it is asked
// for. Synthetic ICCIDs only.
type stockCountRepoSpy struct {
	counts []*dom.Count
	scopes []string // "tenant|brand" of every call
}

func (s *stockCountRepoSpy) note(t, b string) { s.scopes = append(s.scopes, t+"|"+b) }
func (s *stockCountRepoSpy) find(t, b string, ok func(*dom.Count) bool) *dom.Count {
	for _, c := range s.counts {
		if c.TenantID == t && c.BrandID == b && ok(c) {
			return c
		}
	}
	return nil
}
func (s *stockCountRepoSpy) Reconcile(_ context.Context, c *dom.Count, _ []dom.Line) error {
	s.note(c.TenantID, c.BrandID)
	c.CountID = uuid.NewString()
	s.counts = append(s.counts, c)
	return nil
}
func (s *stockCountRepoSpy) GetByID(_ context.Context, t, b, id string) (*dom.Count, error) {
	s.note(t, b)
	return s.find(t, b, func(c *dom.Count) bool { return c.CountID == id }), nil
}
func (s *stockCountRepoSpy) GetByReference(_ context.Context, t, b, ref string) (*dom.Count, error) {
	s.note(t, b)
	return s.find(t, b, func(c *dom.Count) bool { return c.CountReference == ref }), nil
}
func (s *stockCountRepoSpy) List(_ context.Context, t, b, _ string, _, _ int) ([]dom.Count, error) {
	s.note(t, b)
	return []dom.Count{}, nil
}
func (s *stockCountRepoSpy) Lines(_ context.Context, t, b, _, _ string, _, _ int) ([]dom.Line, error) {
	s.note(t, b)
	return []dom.Line{}, nil
}
func (s *stockCountRepoSpy) Findings(_ context.Context, t, b, _, _, _ string, _, _ int) ([]dom.Finding, error) {
	s.note(t, b)
	return []dom.Finding{}, nil
}

type passTx struct{}

func (passTx) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

type recordingOutbox struct{}

func (recordingOutbox) Create(context.Context, *outbox.Outbox) error { return nil }

func newStockCountRig(t *testing.T) (*activationRig, *stockCountRepoSpy) {
	t.Helper()
	spy := &stockCountRepoSpy{}
	uc := ucstockcount.New(ucstockcount.Deps{Repo: spy, Outbox: recordingOutbox{}, Tx: passTx{}})
	v := devVerifier(t)
	h := NewHTTPHandler(nil, nil).WithStockCounts(uc)
	return &activationRig{
		router:   NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), h, v, http.NotFoundHandler(), idempotency.NewMemoryStore(time.Hour)),
		verifier: v,
	}, spy
}

func countBody(ref string, declared int, iccids ...string) string {
	b, _ := json.Marshal(map[string]any{"count_reference": ref, "location_code": "wh-a", "counted_by": "counter",
		"counted_at": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), "declared_total": declared, "iccids": iccids})
	return string(b)
}

const scA, scB = "89012401980000000001", "89012401980000000002" // synthetic

// Every stock-count route answers 400 BRAND_REQUIRED for a credential without
// a usable brand, and the repository is never asked.
func TestStockCountRoutesRequireABrand(t *testing.T) {
	rig, spy := newStockCountRig(t)
	id := uuid.NewString()
	for _, brand := range []string{"", "00000000-0000-0000-0000-000000000000", "not-a-brand"} {
		tok := rig.token(t, brand, "order:sim-inventory")
		for i, rt := range []struct{ method, path, body string }{
			{"POST", "/v1/sim-inventory/stock-counts", countBody("c-1", 1, scA)},
			{"GET", "/v1/sim-inventory/stock-counts", ""},
			{"GET", "/v1/sim-inventory/stock-counts/" + id, ""},
			{"GET", "/v1/sim-inventory/stock-counts/" + id + "/findings", ""},
			{"GET", "/v1/sim-inventory/stock-counts/" + id + "/lines", ""},
		} {
			key := ""
			if rt.method == "POST" {
				key = fmt.Sprintf("k-%s-%d", brand, i)
			}
			rec := rig.do(rt.method, rt.path, tok, key, rt.body)
			if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "BRAND_REQUIRED" {
				t.Errorf("%s %s brand %q: %d %s", rt.method, rt.path, brand, rec.Code, rec.Body.String())
			}
		}
	}
	if len(spy.scopes) != 0 {
		t.Fatalf("the repository was asked without a brand: %v", spy.scopes)
	}
}

// Tenant and brand come from the token: neither body fields nor headers of an
// ordinary credential choose them.
func TestStockCountScopeComesFromTheToken(t *testing.T) {
	rig, spy := newStockCountRig(t)
	other := "33333333-3333-4333-8333-333333333333"
	var body map[string]any
	_ = json.Unmarshal([]byte(countBody("c-scope", 1, scA)), &body)
	body["tenant_id"], body["brand_id"] = other, other
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/v1/sim-inventory/stock-counts", strings.NewReader(string(raw)))
	req.Header.Set("Authorization", "Bearer "+rig.token(t, mtBrand, "order:sim-inventory"))
	req.Header.Set("Idempotency-Key", "k-scope")
	req.Header.Set("X-Tenant-ID", other)
	req.Header.Set("X-Brand-ID", other)
	rec := httptest.NewRecorder()
	rig.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	for _, s := range spy.scopes {
		if s != mtTenant+"|"+mtBrand {
			t.Fatalf("repository asked for %s; want only the token's tenant and brand", s)
		}
	}
}

func TestStockCountSubmitAnswers(t *testing.T) {
	rig, _ := newStockCountRig(t)
	tok := rig.token(t, mtBrand, "order:sim-inventory")
	first := rig.do("POST", "/v1/sim-inventory/stock-counts", tok, "k-1", countBody("c-1", 2, scA, scB))
	if first.Code != http.StatusCreated {
		t.Fatalf("%d %s", first.Code, first.Body.String())
	}
	var c dom.Count
	_ = json.Unmarshal(first.Body.Bytes(), &c)
	// The same payload under a new Idempotency-Key returns the stored count.
	again := rig.do("POST", "/v1/sim-inventory/stock-counts", tok, "k-2", countBody("c-1", 2, scA, scB))
	var c2 dom.Count
	_ = json.Unmarshal(again.Body.Bytes(), &c2)
	if again.Code != http.StatusOK || c2.CountID != c.CountID {
		t.Fatalf("replay %d %s", again.Code, again.Body.String())
	}
	if rec := rig.do("POST", "/v1/sim-inventory/stock-counts", tok, "k-3", countBody("c-1", 1, scA)); rec.Code != http.StatusConflict ||
		errorCode(t, rec) != "COUNT_REFERENCE_CONFLICT" {
		t.Fatalf("other payload %d %s", rec.Code, rec.Body.String())
	}
	if rec := rig.do("GET", "/v1/sim-inventory/stock-counts/"+c.CountID, tok, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("get %d", rec.Code)
	}
	for name, c := range map[string]struct {
		body, key, code string
		status          int
	}{
		"control total":  {countBody("c-2", 3, scA, scB), "k-4", "CONTROL_TOTAL_MISMATCH", 400},
		"no ICCID":       {countBody("c-3", 0), "k-5", "TOO_MANY_LINES", 400},
		"numeric ICCID":  {`{"count_reference":"c-4","location_code":"A","counted_by":"x","counted_at":"2026-12-01T00:00:00Z","declared_total":1,"iccids":[89012401980000000001]}`, "k-6", "INVALID_JSON", 400},
		"future":         {`{"count_reference":"c-5","location_code":"A","counted_by":"x","counted_at":"2999-01-01T00:00:00Z","declared_total":1,"iccids":["` + scA + `"]}`, "k-7", "INVALID_INPUT", 400},
		"no idempotency": {countBody("c-6", 1, scA), "", "MISSING_IDEMPOTENCY_KEY", 400},
	} {
		rec := rig.do("POST", "/v1/sim-inventory/stock-counts", tok, c.key, c.body)
		if rec.Code != c.status || errorCode(t, rec) != c.code {
			t.Errorf("%s: %d %s; want %d %s", name, rec.Code, rec.Body.String(), c.status, c.code)
		}
	}
}

func TestStockCountUnknownCountIsNotFound(t *testing.T) {
	rig, _ := newStockCountRig(t)
	tok := rig.token(t, mtBrand, "order:sim-inventory")
	for _, p := range []string{"/" + uuid.NewString(), "/" + uuid.NewString() + "/findings", "/" + uuid.NewString() + "/lines", "/not-a-uuid"} {
		if rec := rig.do("GET", "/v1/sim-inventory/stock-counts"+p, tok, "", ""); rec.Code != http.StatusNotFound || errorCode(t, rec) != "NOT_FOUND" {
			t.Errorf("%s: %d %s", p, rec.Code, rec.Body.String())
		}
	}
	if rec := rig.do("GET", "/v1/sim-inventory/stock-counts?location_code=%01", tok, "", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("bad location filter: %d", rec.Code)
	}
}

// 50,000 ICCIDs, even written with spaces, fit in the body limit and are
// accepted; 50,001 are refused; a body over the limit is 413.
func TestStockCountBodyLimits(t *testing.T) {
	rig, _ := newStockCountRig(t)
	tok := rig.token(t, mtBrand, "order:sim-inventory")
	ids := make([]string, dom.MaxLines+1)
	for i := range ids {
		ids[i] = fmt.Sprintf("8901 2401 98%02d %04d %04d", i/100000000, (i/10000)%10000, i%10000)
	}
	full := countBody("c-50k", dom.MaxLines, ids[:dom.MaxLines]...)
	if len(full) >= StockCountMaxBody {
		t.Fatalf("a 50,000-line count is %d bytes, over the %d limit", len(full), StockCountMaxBody)
	}
	if rec := rig.do("POST", "/v1/sim-inventory/stock-counts", tok, "k-50k", full); rec.Code != http.StatusCreated {
		t.Fatalf("50,000 lines: %d %s", rec.Code, rec.Body.String()[:200])
	}
	if rec := rig.do("POST", "/v1/sim-inventory/stock-counts", tok, "k-50001", countBody("c-50001", dom.MaxLines+1, ids...)); rec.Code != http.StatusBadRequest ||
		errorCode(t, rec) != "TOO_MANY_LINES" {
		t.Fatalf("50,001 lines: %d", rec.Code)
	}
	huge := countBody("c-huge", 1, strings.Repeat("9", StockCountMaxBody))
	if rec := rig.do("POST", "/v1/sim-inventory/stock-counts", tok, "k-huge", huge); rec.Code != http.StatusRequestEntityTooLarge ||
		errorCode(t, rec) != "PAYLOAD_TOO_LARGE" {
		t.Fatalf("oversized body: %d %s", rec.Code, rec.Body.String())
	}
}
