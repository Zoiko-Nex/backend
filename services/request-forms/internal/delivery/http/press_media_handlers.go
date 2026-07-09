package http

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	domain "zoikonex/request-forms/internal/domain/pressmedia"
	"zoikonex/request-forms/internal/repository/postgres"
	pmuc "zoikonex/request-forms/internal/usecase/pressmedia"
)

// pressInquiryResponse is the JSON view returned to callers.
type pressInquiryResponse struct {
	PressInquiryID string  `json:"press_inquiry_id"`
	FullName       string  `json:"full_name"`
	Organization   string  `json:"organization,omitempty"`
	InquiryType    string  `json:"inquiry_type"`
	DeadlineUTC    string  `json:"deadline_utc"`
	MailStatus     string  `json:"mail_status"`
	MailError      string  `json:"mail_error,omitempty"`
	MailedAt       *string `json:"mailed_at,omitempty"`
	CreatedAt      string  `json:"created_at"`
}

func toPressResponse(p *domain.PressInquiry) pressInquiryResponse {
	resp := pressInquiryResponse{
		PressInquiryID: p.PressInquiryID,
		FullName:       p.FullName,
		Organization:   p.Organization,
		InquiryType:    p.InquiryType,
		DeadlineUTC:    p.Deadline.Format("2006-01-02T15:04:05Z07:00"),
		MailStatus:     p.MailStatus,
		MailError:      p.MailError,
		CreatedAt:      p.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
	}
	if p.MailedAt != nil {
		s := p.MailedAt.Format("2006-01-02T15:04:05Z07:00")
		resp.MailedAt = &s
	}
	return resp
}

// parseDeadline accepts RFC3339 ("2006-01-02T15:04:05Z07:00") first, then the
// seconds-less "2006-01-02T15:04Z07:00" that datetime-local inputs commonly
// produce. Returns the zero time and false on an unparseable value.
func parseDeadline(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04Z07:00", "2006-01-02T15:04:05", "2006-01-02T15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// SubmitPressInquiry — POST /v1/press-media
//
// The submission is always persisted. mail_status in the response tells the
// caller whether the admin notification was delivered; on failure mail_error
// carries the reason (mail_status = NOT_SENT).
func (h *HTTPHandler) SubmitPressInquiry(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FullName     string `json:"full_name"`
		Organization string `json:"organization"`
		InquiryType  string `json:"inquiry_type"`
		DeadlineUTC  string `json:"deadline_utc"`
		Details      string `json:"details"`
		SourcePage   string `json:"source_page"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respond(w, http.StatusBadRequest, map[string]any{
			"code":    "INVALID_INPUT",
			"message": "Request body is not valid JSON.",
		})
		return
	}

	deadline, ok := parseDeadline(req.DeadlineUTC)
	if !ok {
		respond(w, http.StatusUnprocessableEntity, map[string]any{
			"code":    "VALIDATION_ERROR",
			"message": "deadline is required and must be a valid date/time",
		})
		return
	}

	result, err := h.pressUsecase.Submit(r.Context(), pmuc.SubmitRequest{
		PressInquiryID: newUUID(),
		FullName:       req.FullName,
		Organization:   req.Organization,
		InquiryType:    req.InquiryType,
		Deadline:       deadline,
		Details:        req.Details,
		SourcePage:     defaultPressSourcePage(req.SourcePage),
		CorrelationID:  postgres.GetCorrelationID(r.Context()),
	})
	if err != nil {
		h.logger.ErrorContext(r.Context(), "press media inquiry submission failed", slog.String("error", err.Error()))
		respond(w, http.StatusUnprocessableEntity, map[string]any{
			"code":    "VALIDATION_ERROR",
			"message": err.Error(),
		})
		return
	}

	respond(w, http.StatusCreated, toPressResponse(result))
}

// ListPressInquiries — GET /v1/press-media?mail_status=NOT_SENT&limit=50
func (h *HTTPHandler) ListPressInquiries(w http.ResponseWriter, r *http.Request) {
	mailStatus := r.URL.Query().Get("mail_status")
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}

	items, err := h.pressUsecase.List(r.Context(), mailStatus, limit)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "list press media inquiries failed", slog.String("error", err.Error()))
		respond(w, http.StatusInternalServerError, map[string]any{
			"code":    "INTERNAL_ERROR",
			"message": "Failed to list press media inquiries.",
		})
		return
	}

	out := make([]pressInquiryResponse, 0, len(items))
	for i := range items {
		out = append(out, toPressResponse(&items[i]))
	}
	respond(w, http.StatusOK, map[string]any{"press_media_inquiries": out})
}

// GetPressInquiry — GET /v1/press-media/{id}
func (h *HTTPHandler) GetPressInquiry(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respond(w, http.StatusBadRequest, map[string]any{
			"code":    "INVALID_INPUT",
			"message": "Press inquiry ID is required.",
		})
		return
	}

	p, err := h.pressUsecase.Get(r.Context(), id)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "get press media inquiry failed", slog.String("error", err.Error()))
		respond(w, http.StatusInternalServerError, map[string]any{
			"code":    "INTERNAL_ERROR",
			"message": "Failed to fetch press media inquiry.",
		})
		return
	}
	if p == nil {
		respond(w, http.StatusNotFound, map[string]any{
			"code":    "NOT_FOUND",
			"message": "Press media inquiry not found.",
		})
		return
	}
	respond(w, http.StatusOK, toPressResponse(p))
}

func defaultPressSourcePage(s string) string {
	if s == "" {
		return "/press-media"
	}
	return s
}
