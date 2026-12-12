package http

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"

	"zoikonex/integration-ecosystem/internal/adapter/nexus"
	domgr "zoikonex/integration-ecosystem/internal/domain/guardrail"
	referencedata "zoikonex/integration-ecosystem/reference-data"
)

// ApplyReferenceData godoc
// POST /v1/connectors/{id}/reference-data/apply
//
// Applies the reference documents this service ships for the connector's
// provider (reference-data/<provider>/): its result-code registry and its rate
// policies. It does exactly what uploading those two files to
// POST …/result-codes/import and PUT …/rate-policies does, through the same
// code, so the rules cannot drift between the two paths.
//
// It exists so setting up a connector does not depend on an operator having the
// backend repository at the right revision and picking the right two files.
//
// Both steps are idempotent (codes upsert by code and message match; policies
// replace by name and keep budgets already spent), so a retry after a partial
// failure is safe. They are not one transaction: if the second step fails the
// first has landed, and the 207 answer says which.
//
// Requires integration:mapping:write (result codes) and
// integration:connector:write (rate policies): one action must not let either
// scope change what only the other may.
func (h *HTTPHandler) ApplyReferenceData(w http.ResponseWriter, r *http.Request) {
	if h.resultCodes == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED", "the result-code registry is not configured")
		return
	}
	if !h.guardrailsReady(w, r) {
		return
	}
	connectorID := r.PathValue("id")

	connector, err := h.connectorUsecase.GetConnector(r.Context(), connectorID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ApplyReferenceData: connector lookup failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "could not load the connector")
		return
	}
	if connector == nil {
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "no such connector in this tenant")
		return
	}

	docs, ok := referencedata.For(nexus.NormalizeProviderName(connector.ProviderName))
	if !ok {
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "NO_REFERENCE_DATA",
			"this service ships no reference data for provider "+connector.ProviderName+"; import its documents instead")
		return
	}

	var codes resultCodeDocument
	var policies struct {
		RatePolicies []domgr.RatePolicy `json:"rate_policies"`
	}
	if err := decodeStrict(docs.ResultCodes, &codes); err != nil {
		h.logger.ErrorContext(r.Context(), "ApplyReferenceData: embedded result codes unreadable", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "the shipped result-code document could not be read")
		return
	}
	if err := decodeStrict(docs.RatePolicies, &policies); err != nil {
		h.logger.ErrorContext(r.Context(), "ApplyReferenceData: embedded rate policies unreadable", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "the shipped rate-policy document could not be read")
		return
	}

	actor := ActorFromContext(r.Context())
	imported, err := h.resultCodes.Import(r.Context(), codes.importRequest(connectorID, actor))
	if err != nil {
		h.writeResultCodeImportError(w, r, err)
		return
	}
	saved, err := h.guardrails.SetRatePolicies(r.Context(), connectorID, actor, policies.RatePolicies)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ApplyReferenceData: rate policies failed after result codes landed",
			slog.String("connector_id", connectorID), slog.String("error", err.Error()))
		respond(w, http.StatusMultiStatus, map[string]any{
			"status":       "PARTIAL",
			"result_codes": imported,
			"error":        "result codes were applied; the rate policies were not. Retrying is safe.",
		})
		return
	}

	respond(w, http.StatusOK, map[string]any{
		"status":          "APPLIED",
		"source_document": codes.SourceDocument,
		"source_version":  codes.SourceVersion,
		"result_codes":    imported,
		"rate_policies":   len(saved),
	})
}

// decodeStrict decodes a shipped document, ignoring only the "$comment" key the
// reference files carry for human readers.
func decodeStrict(raw []byte, into any) error {
	var withoutComment map[string]json.RawMessage
	if err := json.Unmarshal(raw, &withoutComment); err != nil {
		return err
	}
	delete(withoutComment, "$comment")
	clean, err := json.Marshal(withoutComment)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(clean))
	dec.DisallowUnknownFields()
	return dec.Decode(into)
}
