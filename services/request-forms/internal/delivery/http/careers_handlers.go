package http

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	domain "zoikonex/request-forms/internal/domain/careers"
	"zoikonex/request-forms/internal/repository/postgres"
	cauc "zoikonex/request-forms/internal/usecase/careers"
)

// careerApplicationResponse is the JSON view returned to callers. The résumé
// bytes are never echoed back — only its metadata.
type careerApplicationResponse struct {
	CareerApplicationID string  `json:"career_application_id"`
	FullName            string  `json:"full_name"`
	Email               string  `json:"email"`
	Phone               string  `json:"phone,omitempty"`
	LinkedInURL         string  `json:"linkedin_url,omitempty"`
	PortfolioURL        string  `json:"portfolio_url,omitempty"`
	Role                string  `json:"role,omitempty"`
	ResumeFilename      string  `json:"resume_filename"`
	ResumeContentType   string  `json:"resume_content_type"`
	ResumeSize          int64   `json:"resume_size"`
	ResumeURL           string  `json:"resume_url"`
	Consent             bool    `json:"consent"`
	MailStatus          string  `json:"mail_status"`
	MailError           string  `json:"mail_error,omitempty"`
	MailedAt            *string `json:"mailed_at,omitempty"`
	CreatedAt           string  `json:"created_at"`
}

func toCareerResponse(c *domain.CareerApplication) careerApplicationResponse {
	resp := careerApplicationResponse{
		CareerApplicationID: c.CareerApplicationID,
		FullName:            c.FullName,
		Email:               c.Email,
		Phone:               c.Phone,
		LinkedInURL:         c.LinkedInURL,
		PortfolioURL:        c.PortfolioURL,
		Role:                c.Role,
		ResumeFilename:      c.ResumeFilename,
		ResumeContentType:   c.ResumeContentType,
		ResumeSize:          c.ResumeSize,
		ResumeURL:           "/v1/careers/" + c.CareerApplicationID + "/resume",
		Consent:             c.Consent,
		MailStatus:          c.MailStatus,
		MailError:           c.MailError,
		CreatedAt:           c.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
	}
	if c.MailedAt != nil {
		s := c.MailedAt.Format("2006-01-02T15:04:05Z07:00")
		resp.MailedAt = &s
	}
	return resp
}

// decodeResumeBase64 accepts a raw base64 string or a data URL
// ("data:application/pdf;base64,....") and returns the decoded bytes.
func decodeResumeBase64(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "data:") {
		if i := strings.IndexByte(s, ','); i != -1 {
			s = s[i+1:]
		}
	}
	// Tolerate URL-safe alphabets and missing padding.
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
}

// SubmitCareerApplication — POST /v1/careers
//
// The application (including the résumé) is always persisted. mail_status in the
// response tells the caller whether the admin notification was delivered; on
// failure mail_error carries the reason (mail_status = NOT_SENT).
func (h *HTTPHandler) SubmitCareerApplication(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FullName          string `json:"full_name"`
		Email             string `json:"email"`
		Phone             string `json:"phone"`
		LinkedInURL       string `json:"linkedin_url"`
		PortfolioURL      string `json:"portfolio_url"`
		Experience        string `json:"experience"`
		Motivation        string `json:"motivation"`
		Role              string `json:"role"`
		ResumeFilename    string `json:"resume_filename"`
		ResumeContentType string `json:"resume_content_type"`
		ResumeBase64      string `json:"resume_base64"`
		Consent           bool   `json:"consent"`
		SourcePage        string `json:"source_page"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respond(w, http.StatusBadRequest, map[string]any{
			"code":    "INVALID_INPUT",
			"message": "Request body is not valid JSON.",
		})
		return
	}

	var resumeData []byte
	if strings.TrimSpace(req.ResumeBase64) != "" {
		decoded, err := decodeResumeBase64(req.ResumeBase64)
		if err != nil {
			respond(w, http.StatusBadRequest, map[string]any{
				"code":    "INVALID_INPUT",
				"message": "résumé is not valid base64.",
			})
			return
		}
		resumeData = decoded
	}

	result, err := h.careersUsecase.Submit(r.Context(), cauc.SubmitRequest{
		CareerApplicationID: newUUID(),
		FullName:            req.FullName,
		Email:               req.Email,
		Phone:               req.Phone,
		LinkedInURL:         req.LinkedInURL,
		PortfolioURL:        req.PortfolioURL,
		Experience:          req.Experience,
		Motivation:          req.Motivation,
		Role:                req.Role,
		ResumeFilename:      req.ResumeFilename,
		ResumeContentType:   req.ResumeContentType,
		ResumeData:          resumeData,
		Consent:             req.Consent,
		SourcePage:          defaultCareersSourcePage(req.SourcePage),
		CorrelationID:       postgres.GetCorrelationID(r.Context()),
	})
	if err != nil {
		h.logger.ErrorContext(r.Context(), "career application submission failed", slog.String("error", err.Error()))
		respond(w, http.StatusUnprocessableEntity, map[string]any{
			"code":    "VALIDATION_ERROR",
			"message": err.Error(),
		})
		return
	}

	respond(w, http.StatusCreated, toCareerResponse(result))
}

// ListCareerApplications — GET /v1/careers?mail_status=NOT_SENT&limit=50
func (h *HTTPHandler) ListCareerApplications(w http.ResponseWriter, r *http.Request) {
	mailStatus := r.URL.Query().Get("mail_status")
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}

	items, err := h.careersUsecase.List(r.Context(), mailStatus, limit)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "list career applications failed", slog.String("error", err.Error()))
		respond(w, http.StatusInternalServerError, map[string]any{
			"code":    "INTERNAL_ERROR",
			"message": "Failed to list career applications.",
		})
		return
	}

	out := make([]careerApplicationResponse, 0, len(items))
	for i := range items {
		out = append(out, toCareerResponse(&items[i]))
	}
	respond(w, http.StatusOK, map[string]any{"career_applications": out})
}

// GetCareerApplication — GET /v1/careers/{id}
func (h *HTTPHandler) GetCareerApplication(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respond(w, http.StatusBadRequest, map[string]any{
			"code":    "INVALID_INPUT",
			"message": "Career application ID is required.",
		})
		return
	}

	c, err := h.careersUsecase.Get(r.Context(), id)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "get career application failed", slog.String("error", err.Error()))
		respond(w, http.StatusInternalServerError, map[string]any{
			"code":    "INTERNAL_ERROR",
			"message": "Failed to fetch career application.",
		})
		return
	}
	if c == nil {
		respond(w, http.StatusNotFound, map[string]any{
			"code":    "NOT_FOUND",
			"message": "Career application not found.",
		})
		return
	}
	respond(w, http.StatusOK, toCareerResponse(c))
}

func defaultCareersSourcePage(s string) string {
	if s == "" {
		return "/careers"
	}
	return s
}

// DownloadCareerResume — GET /v1/careers/{id}/resume
//
// Streams the stored résumé back as a file download. This is the only careers
// endpoint that returns the résumé bytes; list/detail return metadata only.
func (h *HTTPHandler) DownloadCareerResume(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respond(w, http.StatusBadRequest, map[string]any{
			"code":    "INVALID_INPUT",
			"message": "Career application ID is required.",
		})
		return
	}

	data, filename, contentType, ok, err := h.careersUsecase.GetResume(r.Context(), id)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "download résumé failed", slog.String("error", err.Error()))
		respond(w, http.StatusInternalServerError, map[string]any{
			"code":    "INTERNAL_ERROR",
			"message": "Failed to fetch résumé.",
		})
		return
	}
	if !ok || len(data) == 0 {
		respond(w, http.StatusNotFound, map[string]any{
			"code":    "NOT_FOUND",
			"message": "Résumé not found.",
		})
		return
	}

	if contentType == "" {
		contentType = "application/octet-stream"
	}
	if filename == "" {
		filename = "resume"
	}

	// "attachment" forces a download; the quoted filename tolerates spaces.
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
