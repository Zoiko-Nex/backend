package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	dom "zoikonex/integration-ecosystem/internal/domain/docproposal"
	docproposalUC "zoikonex/integration-ecosystem/internal/usecase/docproposal"
)

// AI-assisted connector onboarding: paste the provider's API documentation,
// read back a proposal, confirm the parts that are right.
//
// The endpoints are deliberately three, not one. A single "analyse and apply"
// call would be smaller and would remove the only place a human can decline
// something — the review step is the feature, and the analysis is what makes it
// cheap enough to be worth doing.

func (h *HTTPHandler) docProposalsReady(w http.ResponseWriter, r *http.Request) bool {
	if h.docProposalUsecase == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "AI_ANALYSIS_NOT_CONFIGURED",
			"AI documentation analysis is not configured on this deployment. Set ANTHROPIC_API_KEY on integration-ecosystem to enable it; connectors can still be configured by hand without it.")
		return false
	}
	return true
}

func (h *HTTPHandler) writeDocProposalError(w http.ResponseWriter, r *http.Request, op string, err error) {
	switch {
	case errors.Is(err, dom.ErrAnalyserDisabled):
		respondHTTPError(w, r, http.StatusServiceUnavailable, "AI_ANALYSIS_NOT_CONFIGURED", err.Error())
	case errors.Is(err, dom.ErrDocumentEmpty), errors.Is(err, dom.ErrNothingSelected):
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, dom.ErrDocumentTooLarge):
		respondHTTPError(w, r, http.StatusRequestEntityTooLarge, "DOCUMENT_TOO_LARGE", err.Error())
	case errors.Is(err, dom.ErrProposalNotFound):
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, dom.ErrNotReviewable):
		respondHTTPError(w, r, http.StatusConflict, "ALREADY_REVIEWED", err.Error())
	case errors.Is(err, dom.ErrUnknownOperations):
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	default:
		h.logger.ErrorContext(r.Context(), op+" failed", slog.String("error", err.Error()))
		// The upstream message is passed through: an analysis failure is
		// usually actionable (a refusal, an output limit, an unreachable API),
		// and "internal error" would send the operator to read our logs for
		// something they could have fixed themselves.
		respondHTTPError(w, r, http.StatusBadGateway, "AI_ANALYSIS_FAILED", err.Error())
	}
}

// AnalyseConnectorDocumentation godoc
// POST /v1/connectors/{id}/doc-proposals
//
// Reads pasted provider documentation and returns a proposal. Registers
// nothing: the response is a draft for review.
func (h *HTTPHandler) AnalyseConnectorDocumentation(w http.ResponseWriter, r *http.Request) {
	if !h.docProposalsReady(w, r) {
		return
	}
	connectorID := r.PathValue("id")
	if connectorID == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Connector ID is required.")
		return
	}

	var req struct {
		Document string `json:"document"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}

	p, err := h.docProposalUsecase.Analyse(r.Context(), docproposalUC.AnalyseRequest{
		ConnectorID: connectorID,
		Document:    req.Document,
		SubmittedBy: ActorFromContext(r.Context()),
	})
	if err != nil {
		h.writeDocProposalError(w, r, "AnalyseConnectorDocumentation", err)
		return
	}
	respond(w, http.StatusCreated, p)
}

// ListConnectorDocProposals godoc
// GET /v1/connectors/{id}/doc-proposals
func (h *HTTPHandler) ListConnectorDocProposals(w http.ResponseWriter, r *http.Request) {
	if !h.docProposalsReady(w, r) {
		return
	}
	proposals, err := h.docProposalUsecase.List(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeDocProposalError(w, r, "ListConnectorDocProposals", err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"proposals": proposals})
}

// GetDocProposal godoc
// GET /v1/doc-proposals/{id}
func (h *HTTPHandler) GetDocProposal(w http.ResponseWriter, r *http.Request) {
	if !h.docProposalsReady(w, r) {
		return
	}
	p, err := h.docProposalUsecase.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeDocProposalError(w, r, "GetDocProposal", err)
		return
	}
	respond(w, http.StatusOK, p)
}

// ApplyDocProposal godoc
// POST /v1/doc-proposals/{id}/apply
//
// Registers the named operations into the capability matrix, UNCERTIFIED.
//
// operation_ids is required and has no "all" shorthand. That is the point of
// the endpoint: the reviewer names what they accepted, and the record shows
// what they declined.
func (h *HTTPHandler) ApplyDocProposal(w http.ResponseWriter, r *http.Request) {
	if !h.docProposalsReady(w, r) {
		return
	}
	var req struct {
		OperationIDs []string `json:"operation_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}

	result, err := h.docProposalUsecase.Apply(r.Context(), r.PathValue("id"), req.OperationIDs, ActorFromContext(r.Context()))
	if err != nil {
		h.writeDocProposalError(w, r, "ApplyDocProposal", err)
		return
	}
	respond(w, http.StatusOK, map[string]any{
		"registered": result.Registered,
		"failed":     result.Failed,
		"note":       "Registered UNCERTIFIED. Each operation must still be certified against the live provider before it carries production traffic.",
	})
}

// DiscardDocProposal godoc
// POST /v1/doc-proposals/{id}/discard
func (h *HTTPHandler) DiscardDocProposal(w http.ResponseWriter, r *http.Request) {
	if !h.docProposalsReady(w, r) {
		return
	}
	if err := h.docProposalUsecase.Discard(r.Context(), r.PathValue("id"), ActorFromContext(r.Context())); err != nil {
		h.writeDocProposalError(w, r, "DiscardDocProposal", err)
		return
	}
	respond(w, http.StatusOK, map[string]string{"state": dom.StateDiscarded})
}
