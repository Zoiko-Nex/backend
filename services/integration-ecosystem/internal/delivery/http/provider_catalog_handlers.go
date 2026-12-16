package http

import (
	"net/http"

	"zoikonex/integration-ecosystem/internal/domain/providercatalog"
)

// GetProviderCatalog godoc
// GET /v1/providers/catalog
//
// The fixed settings of every provider ZoikoNex integrates with (#172). The
// console builds its provider choices from this instead of its own copy, so
// the console and the API cannot disagree. Same authentication as reading
// connectors. Holds no tenant data and no secret.
func (h *HTTPHandler) GetProviderCatalog(w http.ResponseWriter, _ *http.Request) {
	respond(w, http.StatusOK, map[string]any{"providers": providercatalog.All()})
}
