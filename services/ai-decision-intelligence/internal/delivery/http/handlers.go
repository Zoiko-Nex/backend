package http

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/zoiko/zoikonex/services/ai-decision-intelligence/internal/usecase/recommendation"
)

type Handler struct {
	recoUsecase recommendation.Usecase
}

func NewHandler(recoUsecase recommendation.Usecase) *Handler {
	return &Handler{recoUsecase: recoUsecase}
}

// ErrorResponse follows the ZoikoNex standard error envelope (Ecosystem §5).
type ErrorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func (h *Handler) CreateRecommendation(w http.ResponseWriter, r *http.Request) {
	var input recommendation.CreateRecommendationInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_JSON", "Failed to parse request body")
		return
	}

	// Extract tenancy from context (set by Middleware)
	tenantID, _ := r.Context().Value("tenant_id").(string)
	brandID, _ := r.Context().Value("brand_id").(string)
	
	input.TenantID = tenantID
	input.BrandID = brandID

	reco, err := h.recoUsecase.Create(r.Context(), input)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "PROCESSING_FAILED", err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(reco)
}

func (h *Handler) ApplyRecommendation(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/v1/ai/recommendations/")
	id = strings.TrimSuffix(id, "/apply")
	
	tenantID, _ := r.Context().Value("tenant_id").(string)

	err := h.recoUsecase.Apply(r.Context(), tenantID, id, "system")
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "ACTION_FAILED", err.Error())
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) Health(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"status": "UP"}`))
}

func (h *Handler) respondError(w http.ResponseWriter, code int, errCode, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(ErrorResponse{
		Error:   errCode,
		Message: message,
	})
}
