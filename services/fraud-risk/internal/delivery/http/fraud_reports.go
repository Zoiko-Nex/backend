package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"

	"github.com/zoiko/zoikonex/packages/platform/clientaddr"

	dom "zoikonex/fraud-risk/internal/domain/fraudreport"
	reportUC "zoikonex/fraud-risk/internal/usecase/fraudreport"
)

// publicPrefix starts every route that needs no sign-in.
const publicPrefix = "/v1/public/"

type reportHandler struct {
	svc     *reportUC.Service
	proxies []netip.Prefix
	logger  *slog.Logger
}

// WithReports adds the public report form and its staff routes.
func (h *HTTPHandler) WithReports(svc *reportUC.Service, proxies []netip.Prefix) *HTTPHandler {
	h.reports = &reportHandler{svc: svc, proxies: proxies, logger: h.logger}
	return h
}

func (h *reportHandler) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+publicPrefix+"fraud-report-forms/{form_id}", h.publicForm)
	mux.HandleFunc("POST "+publicPrefix+"fraud-report-forms/{form_id}/reports", h.submit)
	mux.Handle("GET /v1/fraud-report-forms", requireAction("fraud:read", h.forms))
	mux.Handle("PUT /v1/fraud-report-forms/{brand_id}", requireAction("fraud:write", h.putForm))
	mux.Handle("GET /v1/fraud-cases/{id}/report", requireAction("fraud:read", h.report))
	mux.Handle("GET /v1/fraud-cases/{id}/report/contact", requireAction("fraud:write", h.contact))
	mux.Handle("POST /v1/fraud-cases/{id}/report/documents-given", requireAction("fraud:write", h.giveDocuments))
}

func (h *reportHandler) publicForm(w http.ResponseWriter, r *http.Request) {
	f, err := h.svc.PublicForm(r.Context(), r.PathValue("form_id"))
	h.answer(w, http.StatusOK, f, err)
}

func (h *reportHandler) submit(w http.ResponseWriter, r *http.Request) {
	var in dom.Submission
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "the report could not be read", false)
		return
	}
	// A private address is our own proxy, not the sender: only the form's own
	// limit then applies.
	source := ""
	if a := clientaddr.From(r, h.proxies); a.IsValid() && !a.IsPrivate() && !a.IsLoopback() {
		source = a.String()
	}
	ref, err := h.svc.Submit(r.Context(), r.PathValue("form_id"), source, in)
	h.answer(w, http.StatusCreated, map[string]string{"reference": ref}, err)
}

func (h *reportHandler) forms(w http.ResponseWriter, r *http.Request) {
	f, err := h.svc.Forms(r.Context(), getTenantIDFromCtx(r.Context()))
	h.answer(w, http.StatusOK, map[string]any{"forms": f}, err)
}

func (h *reportHandler) putForm(w http.ResponseWriter, r *http.Request) {
	var f dom.Form
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&f); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "the form could not be read", false)
		return
	}
	f.TenantID, f.BrandID, f.UpdatedBy = getTenantIDFromCtx(r.Context()), r.PathValue("brand_id"), actorOf(r)
	err := h.svc.PutForm(r.Context(), &f)
	h.answer(w, http.StatusOK, &f, err)
}

func (h *reportHandler) report(w http.ResponseWriter, r *http.Request) {
	p, err := h.svc.Report(r.Context(), getTenantIDFromCtx(r.Context()), r.PathValue("id"))
	h.answer(w, http.StatusOK, p, err)
}

func (h *reportHandler) contact(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	c, err := h.svc.Contact(r.Context(), getTenantIDFromCtx(r.Context()), r.PathValue("id"), actorOf(r))
	h.answer(w, http.StatusOK, c, err)
}

func (h *reportHandler) giveDocuments(w http.ResponseWriter, r *http.Request) {
	err := h.svc.GiveDocuments(r.Context(), getTenantIDFromCtx(r.Context()), r.PathValue("id"), actorOf(r))
	h.answer(w, http.StatusOK, map[string]string{"status": "given"}, err)
}

func (h *reportHandler) answer(w http.ResponseWriter, status int, data any, err error) {
	var invalid dom.Invalid
	switch {
	case err == nil:
		writeJSON(w, status, data)
	case errors.As(err, &invalid):
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error(), false)
	case errors.Is(err, dom.ErrFormNotFound), errors.Is(err, dom.ErrReportNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error(), false)
	case errors.Is(err, dom.ErrNoDocuments):
		writeError(w, http.StatusConflict, "STATE_CONFLICT", err.Error(), false)
	case errors.Is(err, dom.ErrTooMany):
		writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", err.Error(), true)
	case errors.Is(err, dom.ErrUnavailable):
		h.logger.Error("fraud report: the personal data vault did not answer", slog.String("error", err.Error()))
		writeError(w, http.StatusServiceUnavailable, "UNAVAILABLE", dom.ErrUnavailable.Error(), true)
	default:
		h.logger.Error("fraud report failed", slog.String("error", err.Error()))
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An internal error occurred", true)
	}
}

func isPublic(path string) bool { return path == "/health" || strings.HasPrefix(path, publicPrefix) }
