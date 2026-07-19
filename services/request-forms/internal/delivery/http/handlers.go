package http

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"

	domain "zoikonex/request-forms/internal/domain/demorequest"
	"zoikonex/request-forms/internal/repository/postgres"
	cauc "zoikonex/request-forms/internal/usecase/careers"
	cuc "zoikonex/request-forms/internal/usecase/contactus"
	uc "zoikonex/request-forms/internal/usecase/demorequest"
	pmuc "zoikonex/request-forms/internal/usecase/pressmedia"
	tsuc "zoikonex/request-forms/internal/usecase/termsservices"
)

// HTTPHandler holds the usecase dependencies for the HTTP delivery layer.
type HTTPHandler struct {
	logger         *slog.Logger
	usecase        uc.Usecase
	pressUsecase   pmuc.Usecase
	contactUsecase cuc.Usecase
	careersUsecase cauc.Usecase
	termsUsecase   tsuc.Usecase
}

func NewHTTPHandler(logger *slog.Logger, usecase uc.Usecase, pressUsecase pmuc.Usecase, contactUsecase cuc.Usecase, careersUsecase cauc.Usecase, termsUsecase tsuc.Usecase) *HTTPHandler {
	return &HTTPHandler{logger: logger, usecase: usecase, pressUsecase: pressUsecase, contactUsecase: contactUsecase, careersUsecase: careersUsecase, termsUsecase: termsUsecase}
}

func respond(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// demoRequestResponse is the JSON view returned to callers.
type demoRequestResponse struct {
	DemoRequestID string  `json:"demo_request_id"`
	FullName      string  `json:"full_name"`
	WorkEmail     string  `json:"work_email"`
	Organization  string  `json:"organization"`
	JobTitle      string  `json:"job_title,omitempty"`
	Country       string  `json:"country"`
	OperatorType  string  `json:"operator_type"`
	MailStatus    string  `json:"mail_status"`
	MailError     string  `json:"mail_error,omitempty"`
	MailedAt      *string `json:"mailed_at,omitempty"`
	CreatedAt     string  `json:"created_at"`
}

func toResponse(d *domain.DemoRequest) demoRequestResponse {
	resp := demoRequestResponse{
		DemoRequestID: d.DemoRequestID,
		FullName:      d.FullName,
		WorkEmail:     d.WorkEmail,
		Organization:  d.Organization,
		JobTitle:      d.JobTitle,
		Country:       d.Country,
		OperatorType:  d.OperatorType,
		MailStatus:    d.MailStatus,
		MailError:     d.MailError,
		CreatedAt:     d.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
	}
	if d.MailedAt != nil {
		s := d.MailedAt.Format("2006-01-02T15:04:05Z07:00")
		resp.MailedAt = &s
	}
	return resp
}

// Health — GET /health (also served by the shared health handler; this is a
// simple fallback for readiness checks).
func (h *HTTPHandler) Health(w http.ResponseWriter, r *http.Request) {
	respond(w, http.StatusOK, map[string]string{"status": "ok", "service": "request-forms"})
}

// SubmitDemoRequest — POST /v1/demo-requests
//
// The submission is always persisted. mail_status in the response tells the
// caller whether the admin notification was delivered; on failure mail_error
// carries the reason (mail_status = NOT_SENT).
func (h *HTTPHandler) SubmitDemoRequest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FullName            string `json:"full_name"`
		WorkEmail           string `json:"work_email"`
		Organization        string `json:"organization"`
		JobTitle            string `json:"job_title"`
		Country             string `json:"country"`
		OperatorType        string `json:"operator_type"`
		ProjectRequirements string `json:"project_requirements"`
		SourcePage          string `json:"source_page"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respond(w, http.StatusBadRequest, map[string]any{
			"code":    "INVALID_INPUT",
			"message": "Request body is not valid JSON.",
		})
		return
	}

	result, err := h.usecase.Submit(r.Context(), uc.SubmitRequest{
		DemoRequestID:       newUUID(),
		FullName:            req.FullName,
		WorkEmail:           req.WorkEmail,
		Organization:        req.Organization,
		JobTitle:            req.JobTitle,
		Country:             req.Country,
		OperatorType:        req.OperatorType,
		ProjectRequirements: req.ProjectRequirements,
		SourcePage:          defaultSourcePage(req.SourcePage),
		CorrelationID:       postgres.GetCorrelationID(r.Context()),
	})
	if err != nil {
		h.logger.ErrorContext(r.Context(), "demo request submission failed", slog.String("error", err.Error()))
		respond(w, http.StatusUnprocessableEntity, map[string]any{
			"code":    "VALIDATION_ERROR",
			"message": err.Error(),
		})
		return
	}

	respond(w, http.StatusCreated, toResponse(result))
}

// ListDemoRequests — GET /v1/demo-requests?mail_status=NOT_SENT&limit=50
func (h *HTTPHandler) ListDemoRequests(w http.ResponseWriter, r *http.Request) {
	mailStatus := r.URL.Query().Get("mail_status")
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}

	items, err := h.usecase.List(r.Context(), mailStatus, limit)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "list demo requests failed", slog.String("error", err.Error()))
		respond(w, http.StatusInternalServerError, map[string]any{
			"code":    "INTERNAL_ERROR",
			"message": "Failed to list demo requests.",
		})
		return
	}

	out := make([]demoRequestResponse, 0, len(items))
	for i := range items {
		out = append(out, toResponse(&items[i]))
	}
	respond(w, http.StatusOK, map[string]any{"demo_requests": out})
}

// GetDemoRequest — GET /v1/demo-requests/{id}
func (h *HTTPHandler) GetDemoRequest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respond(w, http.StatusBadRequest, map[string]any{
			"code":    "INVALID_INPUT",
			"message": "Demo request ID is required.",
		})
		return
	}

	d, err := h.usecase.Get(r.Context(), id)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "get demo request failed", slog.String("error", err.Error()))
		respond(w, http.StatusInternalServerError, map[string]any{
			"code":    "INTERNAL_ERROR",
			"message": "Failed to fetch demo request.",
		})
		return
	}
	if d == nil {
		respond(w, http.StatusNotFound, map[string]any{
			"code":    "NOT_FOUND",
			"message": "Demo request not found.",
		})
		return
	}
	respond(w, http.StatusOK, toResponse(d))
}

func defaultSourcePage(s string) string {
	if s == "" {
		return "/request-a-demo"
	}
	return s
}
