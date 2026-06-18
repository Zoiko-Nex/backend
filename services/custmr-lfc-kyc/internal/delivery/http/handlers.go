package http

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	uckyc "zoikonex/custmr-lfc-kyc/internal/usecase/kyc"
)

type HTTPHandler struct {
	uc uckyc.KYCUsecase
}

func NewHTTPHandler(uc uckyc.KYCUsecase) *HTTPHandler {
	return &HTTPHandler{uc: uc}
}

func tenantFromCtx(r *http.Request) string {
	return GetTenantID(r.Context())
}

// ── Health ───────────────────────────────────────────────────────────────────

func (h *HTTPHandler) Health(w http.ResponseWriter, r *http.Request) {
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok", "service": "custmr-lfc-kyc"})
}

// ── KYC Cases ────────────────────────────────────────────────────────────────

func (h *HTTPHandler) CreateCase(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CustomerID        string `json:"customer_id"`
		BrandID           string `json:"brand_id"`
		VerificationLevel string `json:"verification_level"`
		CorrelationID     string `json:"correlation_id"`
		TraceID           string `json:"trace_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	tenantID := tenantFromCtx(r)
	if req.VerificationLevel == "" {
		req.VerificationLevel = "BASIC"
	}
	c, err := h.uc.OpenCase(r.Context(), req.CustomerID, tenantID, req.BrandID, req.VerificationLevel, req.CorrelationID, req.TraceID)
	if err != nil {
		respondError(w, r, http.StatusUnprocessableEntity, "BUSINESS_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusCreated, c)
}

func (h *HTTPHandler) GetCase(w http.ResponseWriter, r *http.Request) {
	caseID := r.PathValue("id")
	tenantID := tenantFromCtx(r)
	c, err := h.uc.GetCase(r.Context(), tenantID, caseID)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if c == nil {
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "KYC case not found")
		return
	}
	respondJSON(w, http.StatusOK, c)
}

func (h *HTTPHandler) GetCaseByCustomer(w http.ResponseWriter, r *http.Request) {
	customerID := r.PathValue("customer_id")
	tenantID := tenantFromCtx(r)
	c, err := h.uc.GetCaseByCustomer(r.Context(), tenantID, customerID)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if c == nil {
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "KYC case not found")
		return
	}
	respondJSON(w, http.StatusOK, c)
}

func (h *HTTPHandler) ListCases(w http.ResponseWriter, r *http.Request) {
	tenantID := tenantFromCtx(r)
	limit, offset := parsePagination(r)
	cases, err := h.uc.ListCases(r.Context(), tenantID, limit, offset)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]interface{}{"items": cases})
}

func (h *HTTPHandler) UpdateCase(w http.ResponseWriter, r *http.Request) {
	caseID := r.PathValue("id")
	tenantID := tenantFromCtx(r)
	var req struct {
		Action       string `json:"action"`
		ProviderRef  string `json:"provider_ref"`
		ProviderName string `json:"provider_name"`
		ReviewedBy   string `json:"reviewed_by"`
		RiskScore    int    `json:"risk_score"`
		RiskLevel    string `json:"risk_level"`
		Reason       string `json:"reason"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	var err error
	switch req.Action {
	case "SUBMIT":
		_, err = h.uc.SubmitCase(r.Context(), tenantID, caseID, req.ProviderRef, req.ProviderName)
	case "START_REVIEW":
		_, err = h.uc.StartReview(r.Context(), tenantID, caseID)
	case "APPROVE":
		_, err = h.uc.ApproveCase(r.Context(), tenantID, caseID, req.ReviewedBy, req.RiskScore, req.RiskLevel, nil)
	case "REJECT":
		_, err = h.uc.RejectCase(r.Context(), tenantID, caseID, req.ReviewedBy, req.Reason)
	case "EXPIRE":
		_, err = h.uc.ExpireCase(r.Context(), tenantID, caseID)
	default:
		respondError(w, r, http.StatusBadRequest, "INVALID_ACTION", "unknown action: "+req.Action)
		return
	}
	if err != nil {
		respondError(w, r, http.StatusUnprocessableEntity, "BUSINESS_ERROR", err.Error())
		return
	}
	c, err := h.uc.GetCase(r.Context(), tenantID, caseID)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusOK, c)
}

// ── Documents ────────────────────────────────────────────────────────────────

func (h *HTTPHandler) UploadDocument(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CaseID        string `json:"case_id"`
		CustomerID    string `json:"customer_id"`
		DocumentType  string `json:"document_type"`
		StorageRef    string `json:"storage_ref"`
		MimeType      string `json:"mime_type"`
		FileSizeBytes int64  `json:"file_size_bytes"`
		CorrelationID string `json:"correlation_id"`
		TraceID       string `json:"trace_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	tenantID := tenantFromCtx(r)
	d, err := h.uc.UploadDocument(r.Context(), req.CaseID, req.CustomerID, tenantID, req.DocumentType, req.StorageRef, req.MimeType, req.FileSizeBytes, req.CorrelationID, req.TraceID)
	if err != nil {
		respondError(w, r, http.StatusUnprocessableEntity, "BUSINESS_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusCreated, d)
}

func (h *HTTPHandler) GetDocument(w http.ResponseWriter, r *http.Request) {
	docID := r.PathValue("id")
	tenantID := tenantFromCtx(r)
	d, err := h.uc.GetDocument(r.Context(), tenantID, docID)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if d == nil {
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "document not found")
		return
	}
	respondJSON(w, http.StatusOK, d)
}

func (h *HTTPHandler) ListDocumentsByCase(w http.ResponseWriter, r *http.Request) {
	caseID := r.PathValue("case_id")
	tenantID := tenantFromCtx(r)
	docs, err := h.uc.ListDocumentsByCase(r.Context(), tenantID, caseID)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]interface{}{"items": docs})
}

func (h *HTTPHandler) UpdateDocument(w http.ResponseWriter, r *http.Request) {
	docID := r.PathValue("id")
	tenantID := tenantFromCtx(r)
	var req struct {
		Action string `json:"action"`
		Reason string `json:"reason"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	var err error
	switch req.Action {
	case "VERIFY":
		_, err = h.uc.VerifyDocument(r.Context(), tenantID, docID)
	case "REJECT":
		_, err = h.uc.RejectDocument(r.Context(), tenantID, docID, req.Reason)
	default:
		respondError(w, r, http.StatusBadRequest, "INVALID_ACTION", "unknown action: "+req.Action)
		return
	}
	if err != nil {
		respondError(w, r, http.StatusUnprocessableEntity, "BUSINESS_ERROR", err.Error())
		return
	}
	d, err := h.uc.GetDocument(r.Context(), tenantID, docID)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusOK, d)
}

// ── Lifecycle ────────────────────────────────────────────────────────────────

func (h *HTTPHandler) ListLifecycleEvents(w http.ResponseWriter, r *http.Request) {
	customerID := r.PathValue("customer_id")
	tenantID := tenantFromCtx(r)
	limit, offset := parsePagination(r)
	events, err := h.uc.ListLifecycleEvents(r.Context(), tenantID, customerID, limit, offset)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]interface{}{"items": events})
}

func (h *HTTPHandler) GenerateDevToken(verifier *JWTVerifier) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if verifier.jwksURL != "" {
			respondError(w, r, http.StatusForbidden, "FORBIDDEN", "Dev token only available in local dev mode.")
			return
		}

		var req struct {
			TenantID string   `json:"tenant_id"`
			BrandID  string   `json:"brand_id"`
			Scopes   []string `json:"scopes"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			req.TenantID = "00000000-0000-0000-0000-000000000001"
			req.BrandID = "00000000-0000-0000-0000-000000000001"
			req.Scopes = []string{"scope_kyc_write", "scope_kyc_read", "scope_platform_admin"}
		}

		claims := JWTClaims{
			Iss:      "zoiko-dev-issuer",
			Sub:      "dev-user",
			Exp:      time.Now().Add(1 * time.Hour).Unix(),
			TenantID: req.TenantID,
			BrandID:  req.BrandID,
			Groups:   req.Scopes,
		}

		token, err := verifier.SignToken(claims)
		if err != nil {
			respondError(w, r, http.StatusInternalServerError, "SIGN_FAILED", err.Error())
			return
		}

		respondJSON(w, http.StatusOK, map[string]string{"token": token})
	}
}

// ── helpers ──────────────────────────────────────────────────────────────────

func respondJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// respondError writes a standard ZoikoNex error envelope:
// {code, message, details, correlation_id, retryable}
func respondError(w http.ResponseWriter, r *http.Request, code int, errCode, msg string) {
	respondJSON(w, code, map[string]any{
		"code":           errCode,
		"message":        msg,
		"details":        map[string]any{},
		"correlation_id": GetCorrelationID(r.Context()),
		"retryable":      errCode == "INTERNAL_ERROR",
	})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v interface{}) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return false
	}
	return true
}

func parsePagination(r *http.Request) (limit, offset int) {
	limit = 20
	offset = 0
	if l := r.URL.Query().Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil && n > 0 && n <= 100 {
			limit = n
		}
	}
	if o := r.URL.Query().Get("offset"); o != "" {
		if n, err := strconv.Atoi(o); err == nil && n >= 0 {
			offset = n
		}
	}
	return
}

