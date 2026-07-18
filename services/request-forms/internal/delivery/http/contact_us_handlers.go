package http

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"

	domain "zoikonex/request-forms/internal/domain/contactus"
	"zoikonex/request-forms/internal/repository/postgres"
	cuc "zoikonex/request-forms/internal/usecase/contactus"
)

// contactInquiryResponse is the JSON view returned to callers.
type contactInquiryResponse struct {
	ContactUsID string  `json:"contact_us_id"`
	InquiryType string  `json:"inquiry_type"`
	FullName    string  `json:"full_name"`
	WorkEmail   string  `json:"work_email"`
	Country     string  `json:"country"`
	Consent     bool    `json:"consent"`
	MailStatus  string  `json:"mail_status"`
	MailError   string  `json:"mail_error,omitempty"`
	MailedAt    *string `json:"mailed_at,omitempty"`
	CreatedAt   string  `json:"created_at"`
}

func toContactResponse(c *domain.ContactInquiry) contactInquiryResponse {
	resp := contactInquiryResponse{
		ContactUsID: c.ContactUsID,
		InquiryType: c.InquiryType,
		FullName:    c.FullName,
		WorkEmail:   c.WorkEmail,
		Country:     c.Country,
		Consent:     c.Consent,
		MailStatus:  c.MailStatus,
		MailError:   c.MailError,
		CreatedAt:   c.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
	}
	if c.MailedAt != nil {
		s := c.MailedAt.Format("2006-01-02T15:04:05Z07:00")
		resp.MailedAt = &s
	}
	return resp
}

// SubmitContactInquiry — POST /v1/contact-us
//
// The submission is always persisted. mail_status in the response tells the
// caller whether the admin notification was delivered; on failure mail_error
// carries the reason (mail_status = NOT_SENT).
func (h *HTTPHandler) SubmitContactInquiry(w http.ResponseWriter, r *http.Request) {
	var req struct {
		InquiryType string `json:"inquiry_type"`
		FullName    string `json:"full_name"`
		WorkEmail   string `json:"work_email"`
		Country     string `json:"country"`
		Message     string `json:"message"`
		Consent     bool   `json:"consent"`
		SourcePage  string `json:"source_page"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respond(w, http.StatusBadRequest, map[string]any{
			"code":    "INVALID_INPUT",
			"message": "Request body is not valid JSON.",
		})
		return
	}

	result, err := h.contactUsecase.Submit(r.Context(), cuc.SubmitRequest{
		ContactUsID:   newUUID(),
		InquiryType:   req.InquiryType,
		FullName:      req.FullName,
		WorkEmail:     req.WorkEmail,
		Country:       req.Country,
		Message:       req.Message,
		Consent:       req.Consent,
		SourcePage:    defaultContactSourcePage(req.SourcePage),
		CorrelationID: postgres.GetCorrelationID(r.Context()),
	})
	if err != nil {
		h.logger.ErrorContext(r.Context(), "contact inquiry submission failed", slog.String("error", err.Error()))
		respond(w, http.StatusUnprocessableEntity, map[string]any{
			"code":    "VALIDATION_ERROR",
			"message": err.Error(),
		})
		return
	}

	respond(w, http.StatusCreated, toContactResponse(result))
}

// ListContactInquiries — GET /v1/contact-us?mail_status=NOT_SENT&limit=50
func (h *HTTPHandler) ListContactInquiries(w http.ResponseWriter, r *http.Request) {
	mailStatus := r.URL.Query().Get("mail_status")
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}

	items, err := h.contactUsecase.List(r.Context(), mailStatus, limit)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "list contact inquiries failed", slog.String("error", err.Error()))
		respond(w, http.StatusInternalServerError, map[string]any{
			"code":    "INTERNAL_ERROR",
			"message": "Failed to list contact inquiries.",
		})
		return
	}

	out := make([]contactInquiryResponse, 0, len(items))
	for i := range items {
		out = append(out, toContactResponse(&items[i]))
	}
	respond(w, http.StatusOK, map[string]any{"contact_us": out})
}

// GetContactInquiry — GET /v1/contact-us/{id}
func (h *HTTPHandler) GetContactInquiry(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respond(w, http.StatusBadRequest, map[string]any{
			"code":    "INVALID_INPUT",
			"message": "Contact inquiry ID is required.",
		})
		return
	}

	c, err := h.contactUsecase.Get(r.Context(), id)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "get contact inquiry failed", slog.String("error", err.Error()))
		respond(w, http.StatusInternalServerError, map[string]any{
			"code":    "INTERNAL_ERROR",
			"message": "Failed to fetch contact inquiry.",
		})
		return
	}
	if c == nil {
		respond(w, http.StatusNotFound, map[string]any{
			"code":    "NOT_FOUND",
			"message": "Contact inquiry not found.",
		})
		return
	}
	respond(w, http.StatusOK, toContactResponse(c))
}

func defaultContactSourcePage(s string) string {
	if s == "" {
		return "/contact-us"
	}
	return s
}
