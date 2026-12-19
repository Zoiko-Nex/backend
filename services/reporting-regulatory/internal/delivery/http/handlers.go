package http

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"zoikonex/reporting-regulatory/internal/usecase/fccmetrics"

	"zoikonex/reporting-regulatory/internal/delivery/http/mapper"
	exportUC "zoikonex/reporting-regulatory/internal/usecase/export"
)

type HTTPHandler struct {
	logger   *slog.Logger
	exportUC exportUC.Usecase
	// fccUC is nil until its sources are configured.
	fccUC fccmetrics.Usecase
}

func NewHTTPHandler(logger *slog.Logger, exportUC exportUC.Usecase, fccUC fccmetrics.Usecase) *HTTPHandler {
	return &HTTPHandler{logger: logger, exportUC: exportUC, fccUC: fccUC}
}

// POST /v1/exports
func (h *HTTPHandler) CreateExport(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DataResidencyRegion string          `json:"data_residency_region"`
		JurisdictionCode    string          `json:"jurisdiction_code"`
		ExportType          string          `json:"export_type"`
		ReportPeriod        string          `json:"report_period"`
		SourceIDs           json.RawMessage `json:"source_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, "INVALID_REQUEST", "invalid JSON body", false)
		return
	}
	if req.ExportType == "" || req.JurisdictionCode == "" || req.ReportPeriod == "" {
		writeError(w, r, http.StatusBadRequest, "MISSING_FIELDS", "export_type, jurisdiction_code, and report_period are required", false)
		return
	}

	tenantID := GetTenantID(r.Context())
	brandID := GetBrandID(r.Context())
	corrID := GetCorrelationID(r.Context())

	region := req.DataResidencyRegion
	if region == "" {
		region = "us-east-1"
	}

	e, err := h.exportUC.CreateExport(r.Context(), exportUC.CreateExportRequest{
		TenantID:            tenantID,
		BrandID:             brandID,
		DataResidencyRegion: region,
		JurisdictionCode:    req.JurisdictionCode,
		ExportType:          req.ExportType,
		ReportPeriod:        req.ReportPeriod,
		CorrelationID:       corrID,
		SourceIDs:           req.SourceIDs,
	})
	if err != nil {
		h.logger.Error("CreateExport failed", slog.String("error", err.Error()))
		writeError(w, r, http.StatusBadRequest, "CREATE_FAILED", err.Error(), false)
		return
	}
	writeJSON(w, http.StatusCreated, mapper.MapToExportResponse(e))
}

// GET /v1/exports
func (h *HTTPHandler) ListExports(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	exportType := r.URL.Query().Get("export_type")
	status := r.URL.Query().Get("status")
	region := r.URL.Query().Get("region")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))

	exports, err := h.exportUC.ListExports(r.Context(), tenantID, exportType, status, region, limit, offset)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "LIST_FAILED", err.Error(), true)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"exports": mapper.MapToExportList(exports)})
}

// GET /v1/exports/{id}
func (h *HTTPHandler) GetExport(w http.ResponseWriter, r *http.Request) {
	exportID := extractPathID(r.URL.Path, "exports")
	if exportID == "" {
		writeError(w, r, http.StatusBadRequest, "INVALID_REQUEST", "export id is required", false)
		return
	}
	e, err := h.exportUC.GetExport(r.Context(), GetTenantID(r.Context()), exportID)
	if err != nil {
		writeError(w, r, http.StatusNotFound, "NOT_FOUND", err.Error(), false)
		return
	}
	writeJSON(w, http.StatusOK, mapper.MapToExportResponse(e))
}

// POST /v1/exports/{id}/ready
func (h *HTTPHandler) MarkReady(w http.ResponseWriter, r *http.Request) {
	exportID := extractPathID(r.URL.Path, "exports")
	var req struct {
		StorageRef      string `json:"storage_ref"`
		SigningKeyID    string `json:"signing_key_id"`
		Signature       string `json:"signature"`
		EvidenceID      string `json:"evidence_id"`
		PolicyVersionID string `json:"policy_version_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, "INVALID_REQUEST", "invalid JSON body", false)
		return
	}
	e, err := h.exportUC.MarkReady(r.Context(), GetTenantID(r.Context()), exportID,
		req.StorageRef, req.SigningKeyID, req.Signature, req.EvidenceID, req.PolicyVersionID)
	if err != nil {
		writeError(w, r, http.StatusUnprocessableEntity, "TRANSITION_FAILED", err.Error(), false)
		return
	}
	writeJSON(w, http.StatusOK, mapper.MapToExportResponse(e))
}

// POST /v1/exports/{id}/submit
func (h *HTTPHandler) Submit(w http.ResponseWriter, r *http.Request) {
	exportID := extractPathID(r.URL.Path, "exports")
	e, err := h.exportUC.Submit(r.Context(), GetTenantID(r.Context()), exportID)
	if err != nil {
		writeError(w, r, http.StatusUnprocessableEntity, "TRANSITION_FAILED", err.Error(), false)
		return
	}
	writeJSON(w, http.StatusOK, mapper.MapToExportResponse(e))
}

// POST /v1/exports/{id}/acknowledge
func (h *HTTPHandler) Acknowledge(w http.ResponseWriter, r *http.Request) {
	exportID := extractPathID(r.URL.Path, "exports")
	e, err := h.exportUC.Acknowledge(r.Context(), GetTenantID(r.Context()), exportID)
	if err != nil {
		writeError(w, r, http.StatusUnprocessableEntity, "TRANSITION_FAILED", err.Error(), false)
		return
	}
	writeJSON(w, http.StatusOK, mapper.MapToExportResponse(e))
}

// POST /v1/exports/{id}/fail
func (h *HTTPHandler) Fail(w http.ResponseWriter, r *http.Request) {
	exportID := extractPathID(r.URL.Path, "exports")
	e, err := h.exportUC.Fail(r.Context(), GetTenantID(r.Context()), exportID)
	if err != nil {
		writeError(w, r, http.StatusUnprocessableEntity, "TRANSITION_FAILED", err.Error(), false)
		return
	}
	writeJSON(w, http.StatusOK, e)
}

// extractPathID pulls the segment after the given key from a URL path.
// e.g. /v1/exports/abc-123/submit → "abc-123" with key "exports"
func extractPathID(path, key string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, p := range parts {
		if p == key && i+1 < len(parts) {
			return parts[i+1]
		}
	}
	return ""
}
