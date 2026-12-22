package http

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/idempotency"

	dom "zoikonex/order-management-provisioning/internal/domain/custody"
	uccustody "zoikonex/order-management-provisioning/internal/usecase/custody"
)

// custodyRepoSpy records which brand and ICCID the custody repository is asked
// for. Synthetic ICCIDs only.
type custodyRepoSpy struct {
	historyCalls []string // "brand|iccid"
	lookups      int
}

func (s *custodyRepoSpy) GetForUpdate(_ context.Context, _, _, _ string) (*dom.SIM, error) {
	s.lookups++
	return nil, nil
}

func (s *custodyRepoSpy) Apply(context.Context, string, *dom.SIM, *dom.Event) error { return nil }

func (s *custodyRepoSpy) History(_ context.Context, _, brandID, iccid string) ([]dom.Event, error) {
	s.historyCalls = append(s.historyCalls, brandID+"|"+iccid)
	return []dom.Event{}, nil
}

func newCustodyRig(t *testing.T) (*activationRig, *custodyRepoSpy) {
	t.Helper()
	spy := &custodyRepoSpy{}
	v := devVerifier(t)
	h := NewHTTPHandler(nil, nil).WithCustody(uccustody.New(spy, nil, nil))
	return &activationRig{
		router:   NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), h, v, http.NotFoundHandler(), idempotency.NewMemoryStore(time.Hour)),
		verifier: v,
	}, spy
}

// A credential that names no usable brand gets 400 BRAND_REQUIRED from the
// custody history, and the repository is never asked (before, an empty brand
// reached the uuid cast and answered 500).
func TestCustodyHistoryWithoutABrandIsBrandRequired(t *testing.T) {
	rig, spy := newCustodyRig(t)
	for _, brand := range []string{"", "00000000-0000-0000-0000-000000000000", "not-a-brand"} {
		rec := rig.do("GET", "/v1/sim-inventory/custody/8901240197000000001", rig.token(t, brand, "order:sim-inventory"), "", "")
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "BRAND_REQUIRED" {
			t.Errorf("brand %q: %d %s; want 400 BRAND_REQUIRED", brand, rec.Code, rec.Body.String())
		}
	}
	if len(spy.historyCalls) != 0 {
		t.Fatalf("the repository was read without a brand: %v", spy.historyCalls)
	}
}

func TestCustodyRecordWithoutABrandIsBrandRequired(t *testing.T) {
	rig, spy := newCustodyRig(t)
	body := `{"upload_reference":"count-1","changes":[{"iccid":"8901240197000000001","custody_state":"IN_STOCK","reason":"counted"}]}`
	for i, brand := range []string{"", "00000000-0000-0000-0000-000000000000", "not-a-brand"} {
		rec := rig.do("POST", "/v1/sim-inventory/custody", rig.token(t, brand, "order:sim-inventory"), "k-custody-"+string(rune('a'+i)), body)
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "BRAND_REQUIRED" {
			t.Errorf("brand %q: %d %s; want 400 BRAND_REQUIRED", brand, rec.Code, rec.Body.String())
		}
	}
	if spy.lookups != 0 {
		t.Fatalf("custody was looked up without a brand (%d lookups)", spy.lookups)
	}
}

// The history is read for the token's brand only, never a brand named in a
// header by an ordinary credential, and a formatted ICCID is asked for by its
// identity (spaces and dashes removed).
func TestCustodyHistoryReadsOnlyTheTokensBrand(t *testing.T) {
	rig, spy := newCustodyRig(t)
	req := httptest.NewRequest("GET", "/v1/sim-inventory/custody/8901%202401-9700%200000%20001", nil)
	req.Header.Set("Authorization", "Bearer "+rig.token(t, mtBrand, "order:sim-inventory"))
	req.Header.Set("X-Tenant-ID", mtTenant)
	req.Header.Set("X-Brand-ID", "33333333-3333-4333-8333-333333333333")
	rec := httptest.NewRecorder()
	rig.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if want := mtBrand + "|8901240197000000001"; len(spy.historyCalls) != 1 || spy.historyCalls[0] != want {
		t.Fatalf("history asked for %v; want [%s]", spy.historyCalls, want)
	}
	if !strings.Contains(rec.Body.String(), `"data":[]`) {
		t.Fatalf("body %s", rec.Body.String())
	}
}
