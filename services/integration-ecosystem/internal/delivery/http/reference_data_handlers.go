package http

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"zoikonex/integration-ecosystem/internal/adapter/nexus"
	domgr "zoikonex/integration-ecosystem/internal/domain/guardrail"
	referencedata "zoikonex/integration-ecosystem/reference-data"
)

// ApplyReferenceData godoc
// POST /v1/connectors/{id}/reference-data/apply
//
// Applies the reference documents this service ships for the connector's
// provider (reference-data/<provider>/): its result-code registry and its rate
// policies. It does what uploading those two files to
// POST …/result-codes/import and PUT …/rate-policies does, through the same
// code, so the rules cannot drift between the two paths.
//
// It exists so setting up a connector does not depend on an operator having the
// backend repository at the right revision and picking the right two files.
//
// It RESETS to the shipped values: a result code or rate policy an operator
// corrected by hand since is overwritten (rows absent from the documents are
// left alone). Unchanged rows and policies are not rewritten, so applying twice
// creates no new versions or events.
//
// The two steps are not one transaction. If the rate policies fail after the
// result codes landed, the answer carries the failure's own status and code
// with status PARTIAL and retry_safe saying whether repeating it can help.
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

	set, unchanged, err := h.applyRatePolicies(r, connectorID, actor, policies.RatePolicies)
	if err != nil {
		status, code, msg := classifyGuardrailError(err)
		h.logger.ErrorContext(r.Context(), "ApplyReferenceData: rate policies failed after result codes landed",
			slog.String("connector_id", connectorID), slog.String("error", err.Error()))
		respond(w, status, map[string]any{
			"status":          "PARTIAL",
			"code":            code,
			"message":         "result codes were applied; the rate policies were not: " + msg,
			"retry_safe":      status == http.StatusInternalServerError,
			"source_document": codes.SourceDocument,
			"source_version":  codes.SourceVersion,
			"result_codes":    imported,
		})
		return
	}

	respond(w, http.StatusOK, map[string]any{
		"status":          "APPLIED",
		"source_document": codes.SourceDocument,
		"source_version":  codes.SourceVersion,
		"result_codes":    imported,
		"rate_policies":   map[string]int{"set": set, "unchanged": unchanged},
	})
}

// applyRatePolicies sets the shipped policies that differ from the connector's
// active ones. Setting a policy always supersedes it with a new version and an
// event, so an unchanged one is skipped rather than re-versioned.
func (h *HTTPHandler) applyRatePolicies(r *http.Request, connectorID, actor string, shipped []domgr.RatePolicy) (set, unchanged int, err error) {
	active, err := h.guardrails.ListRatePolicies(r.Context(), connectorID)
	if err != nil {
		return 0, 0, err
	}
	byName := make(map[string]domgr.RatePolicy, len(active))
	for _, p := range active {
		byName[p.PolicyName] = p
	}
	changed := make([]domgr.RatePolicy, 0, len(shipped))
	for _, p := range shipped {
		// Compare in the form the store keeps (Validate normalizes case and
		// whitespace). An invalid policy is passed on so SetRatePolicies refuses
		// it with its usual answer.
		norm := p
		norm.AppliesTo = slices.Clone(p.AppliesTo)
		if cur, ok := byName[strings.TrimSpace(p.PolicyName)]; ok && norm.Validate() == nil && sameRatePolicy(cur, norm) {
			unchanged++
			continue
		}
		changed = append(changed, p)
	}
	if len(changed) == 0 {
		return 0, unchanged, nil
	}
	saved, err := h.guardrails.SetRatePolicies(r.Context(), connectorID, actor, changed)
	if err != nil {
		return 0, 0, err
	}
	return len(saved), unchanged, nil
}

// sameRatePolicy compares what a policy enforces and where it came from, not
// its identity or audit columns.
func sameRatePolicy(a, b domgr.RatePolicy) bool {
	if a.Scope != b.Scope || a.MaxRequests != b.MaxRequests || a.WindowSeconds != b.WindowSeconds ||
		a.MinIntervalSeconds != b.MinIntervalSeconds || a.SourceReference != b.SourceReference ||
		len(a.AppliesTo) != len(b.AppliesTo) {
		return false
	}
	x, y := slices.Clone(a.AppliesTo), slices.Clone(b.AppliesTo)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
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
