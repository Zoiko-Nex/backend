package http

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"

	domain "zoikonex/request-forms/internal/domain/termsservices"
	"zoikonex/request-forms/internal/repository/postgres"
	tsuc "zoikonex/request-forms/internal/usecase/termsservices"
)

// termsRequestResponse is the JSON view returned to callers.
type termsRequestResponse struct {
	TermsServiceID string  `json:"terms_service_id"`
	Company        string  `json:"company"`
	Role           string  `json:"role"`
	Email          string  `json:"email"`
	CompanyType    string  `json:"company_type"`
	LaunchMarket   string  `json:"launch_market,omitempty"`
	ReviewNeed     string  `json:"review_need"`
	Timeline       string  `json:"timeline,omitempty"`
	Consent        bool    `json:"consent"`
	MailStatus     string  `json:"mail_status"`
	MailError      string  `json:"mail_error,omitempty"`
	MailedAt       *string `json:"mailed_at,omitempty"`
	CreatedAt      string  `json:"created_at"`
}

func toTermsResponse(t *domain.TermsRequest) termsRequestResponse {
	resp := termsRequestResponse{
		TermsServiceID: t.TermsServiceID,
		Company:        t.Company,
		Role:           t.Role,
		Email:          t.Email,
		CompanyType:    t.CompanyType,
		LaunchMarket:   t.LaunchMarket,
		ReviewNeed:     t.ReviewNeed,
		Timeline:       t.Timeline,
		Consent:        t.Consent,
		MailStatus:     t.MailStatus,
		MailError:      t.MailError,
		CreatedAt:      t.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
	}
	if t.MailedAt != nil {
		s := t.MailedAt.Format("2006-01-02T15:04:05Z07:00")
		resp.MailedAt = &s
	}
	return resp
}

// SubmitTermsRequest — POST /v1/terms-and-services
//
// The submission is always persisted. mail_status in the response tells the
// caller whether the admin notification was delivered; on failure mail_error
// carries the reason (mail_status = NOT_SENT).
func (h *HTTPHandler) SubmitTermsRequest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Company      string `json:"company"`
		Role         string `json:"role"`
		Email        string `json:"email"`
		CompanyType  string `json:"company_type"`
		LaunchMarket string `json:"launch_market"`
		ReviewNeed   string `json:"review_need"`
		Timeline     string `json:"timeline"`
		Message      string `json:"message"`
		// Consent is a pointer so an omitted field can be distinguished from an
		// explicit false. The public form validates consent client-side and
		// does not transmit it, so an omitted value defaults to true below.
		Consent    *bool  `json:"consent"`
		SourcePage string `json:"source_page"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respond(w, http.StatusBadRequest, map[string]any{
			"code":    "INVALID_INPUT",
			"message": "Request body is not valid JSON.",
		})
		return
	}

	consent := true
	if req.Consent != nil {
		consent = *req.Consent
	}

	result, err := h.termsUsecase.Submit(r.Context(), tsuc.SubmitRequest{
		TermsServiceID: newUUID(),
		Company:        req.Company,
		Role:           req.Role,
		Email:          req.Email,
		CompanyType:    req.CompanyType,
		LaunchMarket:   req.LaunchMarket,
		ReviewNeed:     req.ReviewNeed,
		Timeline:       req.Timeline,
		Message:        req.Message,
		Consent:        consent,
		SourcePage:     defaultTermsSourcePage(req.SourcePage),
		CorrelationID:  postgres.GetCorrelationID(r.Context()),
	})
	if err != nil {
		h.logger.ErrorContext(r.Context(), "terms request submission failed", slog.String("error", err.Error()))
		respond(w, http.StatusUnprocessableEntity, map[string]any{
			"code":    "VALIDATION_ERROR",
			"message": err.Error(),
		})
		return
	}

	respond(w, http.StatusCreated, toTermsResponse(result))
}

// ListTermsRequests — GET /v1/terms-and-services?mail_status=NOT_SENT&limit=50
func (h *HTTPHandler) ListTermsRequests(w http.ResponseWriter, r *http.Request) {
	mailStatus := r.URL.Query().Get("mail_status")
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}

	items, err := h.termsUsecase.List(r.Context(), mailStatus, limit)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "list terms requests failed", slog.String("error", err.Error()))
		respond(w, http.StatusInternalServerError, map[string]any{
			"code":    "INTERNAL_ERROR",
			"message": "Failed to list terms requests.",
		})
		return
	}

	out := make([]termsRequestResponse, 0, len(items))
	for i := range items {
		out = append(out, toTermsResponse(&items[i]))
	}
	respond(w, http.StatusOK, map[string]any{"terms_services": out})
}

// GetTermsRequest — GET /v1/terms-and-services/{id}
func (h *HTTPHandler) GetTermsRequest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respond(w, http.StatusBadRequest, map[string]any{
			"code":    "INVALID_INPUT",
			"message": "Terms request ID is required.",
		})
		return
	}

	t, err := h.termsUsecase.Get(r.Context(), id)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "get terms request failed", slog.String("error", err.Error()))
		respond(w, http.StatusInternalServerError, map[string]any{
			"code":    "INTERNAL_ERROR",
			"message": "Failed to fetch terms request.",
		})
		return
	}
	if t == nil {
		respond(w, http.StatusNotFound, map[string]any{
			"code":    "NOT_FOUND",
			"message": "Terms request not found.",
		})
		return
	}
	respond(w, http.StatusOK, toTermsResponse(t))
}

func defaultTermsSourcePage(s string) string {
	if s == "" {
		return "/terms-and-services"
	}
	return s
}
