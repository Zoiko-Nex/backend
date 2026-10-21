package http

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"zoikonex/integration-ecosystem/internal/delivery/http/mapper"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
	resultcodeUC "zoikonex/integration-ecosystem/internal/usecase/resultcode"
)

// The ZN-INT-IDD-001 §8 result-code registry surface.
//
// What a provider code means — refusal, pending, provider fault — decides what
// the ledger records for every call. It is data imported from the provider's own
// documents, reviewable and correctable here without a deploy.

// resultCodeService is the registry as the handlers need it.
type resultCodeService interface {
	List(ctx context.Context, connectorID string) ([]resultcode.Entry, error)
	Import(ctx context.Context, req resultcodeUC.ImportRequest) (resultcode.ImportResult, error)
}

// maxResultCodeImport bounds one import. The MVNOC/T-Mobile taxonomy is about
// 250 rows; a document ten times that size is a mistake, not a taxonomy.
const maxResultCodeImport = 2000

// ListResultCodes godoc
// GET /v1/connectors/{id}/result-codes
func (h *HTTPHandler) ListResultCodes(w http.ResponseWriter, r *http.Request) {
	if h.resultCodes == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED", "the result-code registry is not configured")
		return
	}
	rows, err := h.resultCodes.List(r.Context(), r.PathValue("id"))
	if err != nil {
		h.logger.ErrorContext(r.Context(), "list result codes", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "could not list result codes")
		return
	}
	respond(w, http.StatusOK, map[string]any{"result_codes": mapper.MapResultCodes(rows), "count": len(rows)})
}

// ImportResultCodes godoc
// POST /v1/connectors/{id}/result-codes/import
//
// Upserts a provider document's codes by (code, message_match). All or nothing:
// a single invalid row refuses the whole import and names the row.
func (h *HTTPHandler) ImportResultCodes(w http.ResponseWriter, r *http.Request) {
	if h.resultCodes == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED", "the result-code registry is not configured")
		return
	}

	var req struct {
		SourceDocument string             `json:"source_document"`
		SourceVersion  string             `json:"source_version"`
		ResultCodes    []resultcode.Entry `json:"result_codes"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "invalid request body")
		return
	}
	if len(req.ResultCodes) > maxResultCodeImport {
		respondHTTPError(w, r, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE",
			"an import may contain at most 2000 result codes")
		return
	}

	// Provenance given once for the document applies to every row that does not
	// name its own.
	for i := range req.ResultCodes {
		if req.ResultCodes[i].SourceDocument == "" {
			req.ResultCodes[i].SourceDocument = req.SourceDocument
		}
		if req.ResultCodes[i].SourceVersion == "" {
			req.ResultCodes[i].SourceVersion = req.SourceVersion
		}
	}

	result, err := h.resultCodes.Import(r.Context(), resultcodeUC.ImportRequest{
		ConnectorID:    r.PathValue("id"),
		Actor:          ActorFromContext(r.Context()),
		SourceDocument: req.SourceDocument,
		SourceVersion:  req.SourceVersion,
		Entries:        req.ResultCodes,
	})
	var rowErr *resultcode.RowError
	switch {
	case err == nil:
		respond(w, http.StatusOK, result)
	case errors.Is(err, resultcode.ErrConnectorUnknown):
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "connector not found")
	case errors.As(err, &rowErr), errors.Is(err, resultcode.ErrEmptyImport):
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", err.Error())
	default:
		h.logger.ErrorContext(r.Context(), "import result codes", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "could not import result codes")
	}
}
