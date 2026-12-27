package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sftpfilesUC "zoikonex/integration-ecosystem/internal/usecase/sftpfiles"
)

// A credential store outage is a retryable 503 that does not name the Vault
// path; only a login that is really missing asks for onboarding (#220).
func TestUnitSFTPErrorTellsAnOutageFromAMissingLogin(t *testing.T) {
	h := &HTTPHandler{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for _, c := range []struct {
		err       error
		status    int
		code      string
		retryable bool
	}{
		{fmt.Errorf("%w: %w", sftpfilesUC.ErrStoreUnavailable, errors.New("vault read zoikonex/tenants/t1 returned status 503")),
			http.StatusServiceUnavailable, "CREDENTIAL_STORE_UNAVAILABLE", true},
		{sftpfilesUC.ErrNoCredential, http.StatusUnprocessableEntity, "NOT_CONFIGURED", false},
	} {
		rec := httptest.NewRecorder()
		h.sftpError(rec, httptest.NewRequest(http.MethodGet, "/v1/connectors/c1/sftp/files", nil), "ListSFTPFiles", c.err)
		var got struct {
			Code      string `json:"code"`
			Retryable bool   `json:"retryable"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if rec.Code != c.status || got.Code != c.code || got.Retryable != c.retryable {
			t.Errorf("%v: %d %+v", c.err, rec.Code, got)
		}
		if strings.Contains(rec.Body.String(), "tenants/t1") {
			t.Errorf("the answer names the Vault path: %s", rec.Body)
		}
	}
}
