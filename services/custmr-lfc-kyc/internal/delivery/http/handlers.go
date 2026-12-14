package http

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"zoikonex/custmr-lfc-kyc/internal/delivery/http/mapper"
	uckyc "zoikonex/custmr-lfc-kyc/internal/usecase/kyc"
)

type HTTPHandler struct {
	uc uckyc.KYCUsecase
}

func NewHTTPHandler(uc uckyc.KYCUsecase) *HTTPHandler {
	return &HTTPHandler{uc: uc}
}

func tenantFromCtx(r *http.Request) string {
	if v, ok := r.Context().Value(tenantKey{}).(string); ok {
		return v
	}
	return ""
}

func brandFromCtx(r *http.Request) string {
	if v, ok := r.Context().Value(brandKey{}).(string); ok {
		return v
	}
	return ""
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
	// Brand context comes from the JWT; the body value is only a fallback.
	brandID := req.BrandID
	if brandID == "" {
		brandID = brandFromCtx(r)
	}
	c, err := h.uc.OpenCase(r.Context(), req.CustomerID, tenantID, brandID, req.VerificationLevel, req.CorrelationID, req.TraceID)
	if err != nil {
		respondError(w, http.StatusUnprocessableEntity, "BUSINESS_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusCreated, mapper.MapToKYCCaseResponse(c))
}

func (h *HTTPHandler) GetCase(w http.ResponseWriter, r *http.Request) {
	caseID := r.PathValue("id")
	tenantID := tenantFromCtx(r)
	c, err := h.uc.GetCase(r.Context(), tenantID, caseID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if c == nil {
		respondError(w, http.StatusNotFound, "NOT_FOUND", "KYC case not found")
		return
	}
	respondJSON(w, http.StatusOK, mapper.MapToKYCCaseResponse(c))
}

func (h *HTTPHandler) GetCaseByCustomer(w http.ResponseWriter, r *http.Request) {
	customerID := r.PathValue("customer_id")
	tenantID := tenantFromCtx(r)
	c, err := h.uc.GetCaseByCustomer(r.Context(), tenantID, customerID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if c == nil {
		respondError(w, http.StatusNotFound, "NOT_FOUND", "KYC case not found")
		return
	}
	respondJSON(w, http.StatusOK, mapper.MapToKYCCaseResponse(c))
}

func (h *HTTPHandler) ListCases(w http.ResponseWriter, r *http.Request) {
	tenantID := tenantFromCtx(r)
	limit, offset := parsePagination(r)
	cases, err := h.uc.ListCases(r.Context(), tenantID, limit, offset)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]interface{}{"items": mapper.MapToKYCCaseList(cases)})
}

func (h *HTTPHandler) UpdateCase(w http.ResponseWriter, r *http.Request) {
	caseID := r.PathValue("id")
	tenantID := tenantFromCtx(r)
	var req struct {
		Action       string `json:"action"`
		ProviderRef  string `json:"provider_ref"`
		ProviderName string `json:"provider_name"`
		RiskScore    int    `json:"risk_score"`
		RiskLevel    string `json:"risk_level"`
		Reason       string `json:"reason"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	// The reviewer of an approval or rejection is the authenticated caller, never
	// a name from the request body: a body field let any caller record any
	// approver on a regulated KYC decision. reviewed_by in the body is ignored.
	var reviewer string
	if req.Action == "APPROVE" || req.Action == "REJECT" {
		claims := GetClaims(r.Context())
		if claims == nil || strings.TrimSpace(claims.Sub) == "" {
			respondError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "a KYC decision needs an authenticated reviewer")
			return
		}
		reviewer = claims.Sub
	}
	var err error
	switch req.Action {
	case "SUBMIT":
		_, err = h.uc.SubmitCase(r.Context(), tenantID, caseID, req.ProviderRef, req.ProviderName)
	case "START_REVIEW":
		_, err = h.uc.StartReview(r.Context(), tenantID, caseID)
	case "APPROVE":
		_, err = h.uc.ApproveCase(r.Context(), tenantID, caseID, reviewer, req.RiskScore, req.RiskLevel, nil)
	case "REJECT":
		_, err = h.uc.RejectCase(r.Context(), tenantID, caseID, reviewer, req.Reason)
	case "EXPIRE":
		_, err = h.uc.ExpireCase(r.Context(), tenantID, caseID)
	default:
		respondError(w, http.StatusBadRequest, "INVALID_ACTION", "unknown action: "+req.Action)
		return
	}
	if err != nil {
		respondError(w, http.StatusUnprocessableEntity, "BUSINESS_ERROR", err.Error())
		return
	}
	c, err := h.uc.GetCase(r.Context(), tenantID, caseID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusOK, mapper.MapToKYCCaseResponse(c))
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
		respondError(w, http.StatusUnprocessableEntity, "BUSINESS_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusCreated, mapper.MapToDocumentResponse(d))
}

func (h *HTTPHandler) GetDocument(w http.ResponseWriter, r *http.Request) {
	docID := r.PathValue("id")
	tenantID := tenantFromCtx(r)
	d, err := h.uc.GetDocument(r.Context(), tenantID, docID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if d == nil {
		respondError(w, http.StatusNotFound, "NOT_FOUND", "document not found")
		return
	}
	respondJSON(w, http.StatusOK, mapper.MapToDocumentResponse(d))
}

func (h *HTTPHandler) ListDocumentsByCase(w http.ResponseWriter, r *http.Request) {
	caseID := r.PathValue("case_id")
	tenantID := tenantFromCtx(r)
	docs, err := h.uc.ListDocumentsByCase(r.Context(), tenantID, caseID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]interface{}{"items": mapper.MapToDocumentList(docs)})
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
		respondError(w, http.StatusBadRequest, "INVALID_ACTION", "unknown action: "+req.Action)
		return
	}
	if err != nil {
		respondError(w, http.StatusUnprocessableEntity, "BUSINESS_ERROR", err.Error())
		return
	}
	d, err := h.uc.GetDocument(r.Context(), tenantID, docID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusOK, mapper.MapToDocumentResponse(d))
}

// ── Lifecycle ────────────────────────────────────────────────────────────────

func (h *HTTPHandler) ListLifecycleEvents(w http.ResponseWriter, r *http.Request) {
	customerID := r.PathValue("customer_id")
	tenantID := tenantFromCtx(r)
	limit, offset := parsePagination(r)
	events, err := h.uc.ListLifecycleEvents(r.Context(), tenantID, customerID, limit, offset)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]interface{}{"items": mapper.MapToLifecycleEventList(events)})
}

// ── helpers ──────────────────────────────────────────────────────────────────

func respondJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func respondError(w http.ResponseWriter, code int, errCode, msg string) {
	respondJSON(w, code, map[string]string{"error": errCode, "message": msg})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v interface{}) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		respondError(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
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



// GenerateDevToken handles POST /dev/token for local development and smoke testing.
func (h *HTTPHandler) GenerateDevToken(w http.ResponseWriter, r *http.Request) {
var req struct {
TenantID string   `json:"tenant_id"`
Scopes   []string `json:"scopes"`
}
if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
respondError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
return
}
if req.TenantID == "" {
req.TenantID = "00000000-0000-0000-0000-000000000001"
}
respondJSON(w, http.StatusOK, map[string]string{
"token": "dev-token-for-" + req.TenantID,
})
}

