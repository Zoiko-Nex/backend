package http

import (
	"errors"
	"log/slog"
	"net/http"

	"zoikonex/integration-ecosystem/internal/adapter/btwholesale"
	"zoikonex/integration-ecosystem/internal/adapter/nexus"
	"zoikonex/integration-ecosystem/internal/adapter/transatel"
	capabilityUC "zoikonex/integration-ecosystem/internal/usecase/capability"
)

// providerCatalogs maps a provider name to the capability matrix its adapter
// ships.
//
// A provider absent from here has no catalogue to seed, which is a different
// answer from "the seed produced nothing" and is reported as such.
func providerCatalogs(provider string) ([]capabilityUC.CatalogOperation, bool) {
	switch nexus.NormalizeProviderName(provider) {
	case nexus.ProviderName:
		entries := nexus.Catalog()
		out := make([]capabilityUC.CatalogOperation, 0, len(entries))
		for _, e := range entries {
			out = append(out, capabilityUC.CatalogOperation{
				Name:         e.Name,
				Method:       e.Method,
				PathTemplate: e.Path,
				// Retryability is derived from the effect class, not chosen here.
				// Deciding it at the wiring layer is how two call sites come to
				// disagree about whether the same provider call is safe to repeat.
				IsRetryable: e.Effect.Retryable(),
				Description: e.Description,
			})
		}
		return out, true
	case transatel.ProviderName:
		// Transatel (#176): the connectivity-management subscribers calls of the
		// public spec. Only reads are retryable: the spec promises no
		// deduplication on writes.
		entries := transatel.Catalog()
		out := make([]capabilityUC.CatalogOperation, 0, len(entries))
		for _, e := range entries {
			out = append(out, capabilityUC.CatalogOperation{
				Name: e.Name, Method: e.Method, PathTemplate: e.Path,
				IsRetryable: !e.Mutates, Description: e.Description,
			})
		}
		return out, true
	case btwholesale.ProviderName:
		// BT Wholesale (issue #69): the documented APIs 2-7 and 9. Retryability
		// comes from the canonical broadband spec: only address search and line
		// availability are retryable.
		entries := btwholesale.Catalog()
		out := make([]capabilityUC.CatalogOperation, 0, len(entries))
		for _, e := range entries {
			out = append(out, capabilityUC.CatalogOperation{
				Name:         e.Name,
				Method:       e.Method,
				PathTemplate: e.Path,
				IsRetryable:  e.Retryable(),
				Description:  e.Description,
			})
		}
		return out, true
	default:
		return nil, false
	}
}

// SeedCapabilityMatrix godoc
// POST /v1/connectors/{id}/operations/seed
//
// Registers every operation the connector's adapter can call, in one governed
// action, all UNCERTIFIED (INT-ARC-012, INT-LCM-004).
//
// It exists because registering forty-nine operations one call at a time is how
// a matrix ends up half-populated, and a half-populated allowlist fails as an
// "operation not registered" on the one path nobody remembered.
//
// Nothing here can certify anything. Certification means a gate was exercised
// against the provider, and this exercises nothing.
func (h *HTTPHandler) SeedCapabilityMatrix(w http.ResponseWriter, r *http.Request) {
	connectorID := r.PathValue("id")
	if connectorID == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "connector ID is required")
		return
	}
	if h.capabilitySeeder == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED",
			"capability seeding is not configured")
		return
	}

	connector, err := h.connectorUsecase.GetConnector(r.Context(), connectorID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "SeedCapabilityMatrix: connector lookup failed",
			slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "could not load the connector")
		return
	}
	if connector == nil {
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "no such connector in this tenant")
		return
	}

	catalog, ok := providerCatalogs(connector.ProviderName)
	if !ok {
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "NO_CATALOG",
			"no adapter catalogue is available for provider "+connector.ProviderName)
		return
	}

	result, err := h.capabilitySeeder.Seed(r.Context(), connectorID, catalog)
	if err != nil {
		if errors.Is(err, capabilityUC.ErrNothingToSeed) {
			respondHTTPError(w, r, http.StatusUnprocessableEntity, "NO_CATALOG", err.Error())
			return
		}
		// A partial seed still reports what landed: the caller needs to know which
		// operations are missing, and a bare error would send them to diff the
		// matrix by hand.
		h.logger.ErrorContext(r.Context(), "capability matrix partially seeded",
			slog.String("connector_id", connectorID), slog.String("error", err.Error()))
		respond(w, http.StatusMultiStatus, map[string]any{
			"status": "PARTIAL",
			"result": result,
			"error":  err.Error(),
		})
		return
	}

	respond(w, http.StatusOK, map[string]any{
		"status": "SEEDED",
		"result": result,
		"note":   "every operation is UNCERTIFIED; each must pass its gate before production invocation",
	})
}
