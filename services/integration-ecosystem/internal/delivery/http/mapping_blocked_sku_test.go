package http

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	dommap "zoikonex/integration-ecosystem/internal/domain/mapping"
)

// Issue #226: a mapping entry naming DXT0001 or DXT0002 is refused with a
// stable code, also when the repository wraps the domain error.
func TestMappingBlockedInternalSKUIsMapped(t *testing.T) {
	h := &HTTPHandler{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	rec := httptest.NewRecorder()
	err := fmt.Errorf("DXT0001 → SYN-PROVIDER-1: %w", dommap.ErrBlockedInternalSKU)
	h.writeMappingError(rec, httptest.NewRequest(http.MethodPost, "/x", nil), "add entries", err)
	var body struct{ Code string }
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusUnprocessableEntity || body.Code != "BLOCKED_INTERNAL_SKU" {
		t.Fatalf("got %d %s", rec.Code, body.Code)
	}
}
