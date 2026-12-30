package http

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	partyUC "zoikonex/customer-account/internal/usecase/party"
)

func TestPartyTakesANameNotAToken(t *testing.T) {
	h := &HTTPHandler{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), partyUC: partyUC.NewPartyUsecase(nil, nil, nil)}
	for body, want := range map[string]int{
		`{"party_type":"INDIVIDUAL","pii_token":"f2220099-0000-4000-8000-000000000099"}`: http.StatusBadRequest,
		`{not-json`: http.StatusBadRequest,
		`{"party_type":"INDIVIDUAL","first_name":"A","last_name":"B"}`: http.StatusServiceUnavailable, // no vault set up
	} {
		w := httptest.NewRecorder()
		h.CreateParty(w, httptest.NewRequest(http.MethodPost, "/v1/parties", strings.NewReader(body)))
		if w.Code != want {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
}
