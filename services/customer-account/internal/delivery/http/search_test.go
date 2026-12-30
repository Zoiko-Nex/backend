package http

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zoikonex/customer-account/internal/domain/customer"
	dom "zoikonex/customer-account/internal/domain/search"
	searchUC "zoikonex/customer-account/internal/usecase/search"
)

type stubSearchRepo struct {
	dom.Repository
	since  int
	logErr error
}

func (s *stubSearchRepo) Since(context.Context, string, string, time.Time) (int, error) {
	return s.since, nil
}
func (s *stubSearchRepo) ByAccount(context.Context, string, string) ([]customer.Customer, error) {
	return make([]customer.Customer, dom.Limit+1), nil
}
func (s *stubSearchRepo) Log(context.Context, string, string, dom.Query, []string) error {
	return s.logErr
}

func TestUnitSearchCustomers(t *testing.T) {
	account := `{"by":"ACCOUNT","value":"SECRET-1"}`
	for name, c := range map[string]struct {
		who  JWTClaims
		body string
		repo stubSearchRepo
		want int
	}{
		"found":            {JWTClaims{Sub: "u"}, account, stubSearchRepo{}, 200},
		"nobody named":     {JWTClaims{}, account, stubSearchRepo{}, 403},
		"not enough":       {JWTClaims{Sub: "u"}, `{"by":"PHONE","value":"01"}`, stubSearchRepo{}, 400},
		"too many":         {JWTClaims{Sub: "u"}, account, stubSearchRepo{since: dom.PerMinute}, 429},
		"vault not set up": {JWTClaims{Sub: "u"}, `{"by":"NAME","value":"SECRET-1"}`, stubSearchRepo{}, 503},
		"not logged":       {JWTClaims{Sub: "u"}, account, stubSearchRepo{logErr: errors.New("x")}, 500},
	} {
		h := &HTTPHandler{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), search: searchUC.New(&c.repo, nil, nil)}
		r := httptest.NewRequest(http.MethodPost, "/v1/customer-searches", strings.NewReader(c.body))
		w := httptest.NewRecorder()
		h.SearchCustomers(w, r.WithContext(context.WithValue(r.Context(), claimsKey, &c.who)))
		if w.Code != c.want || strings.Contains(w.Body.String(), "SECRET") {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
		if c.want == 200 && (!strings.Contains(w.Body.String(), `"more":true`) || strings.Count(w.Body.String(), `"party_id"`) != dom.Limit) {
			t.Errorf("%s: %s", name, w.Body)
		}
	}
}
