package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	dom "zoikonex/identity-tenancy/internal/domain/brandsetup"
	setupUC "zoikonex/identity-tenancy/internal/usecase/brandsetup"
)

// SetBrandSetup adds the companies, contacts and terms of each brand.
func (h *HTTPHandler) SetBrandSetup(u *setupUC.Usecase) { h.brandSetup = u }

func setupActor(r *http.Request) setupUC.Who {
	who := setupUC.Who{TenantID: GetTenantID(r.Context())}
	if c := GetClaims(r.Context()); c != nil {
		who.Actor, who.SuperAdmin = c.Sub, isPlatformLevelRole(c.Roles)
	}
	return who
}

// GET /v1/brands/{id}/setup
func (h *HTTPHandler) getBrandSetup(w http.ResponseWriter, r *http.Request) {
	if !h.isBrandID(w, r) {
		return
	}
	v, err := h.brandSetup.View(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	h.answerSetup(w, r, http.StatusOK, v, err)
}

// ScopeBrandTerms lets a platform service read the terms in use.
const ScopeBrandTerms = "platform:brand-terms:read"

// GET /v1/brands/{id}/terms
func (h *HTTPHandler) getBrandTerms(w http.ResponseWriter, r *http.Request) {
	c, tenant := platformCaller(w, r, ScopeBrandTerms)
	if c == nil || !h.isBrandID(w, r) {
		return
	}
	t, err := h.brandSetup.Terms(r.Context(), tenant, r.PathValue("id"))
	h.answerSetup(w, r, http.StatusOK, t, err)
}

// POST /v1/brands/{id}/setup
func (h *HTTPHandler) proposeBrandSetup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content dom.Content `json:"content"`
		Reason  string      `json:"reason"`
	}
	if !h.isBrandID(w, r) || !decodeSetup(w, r, &req) {
		return
	}
	s, err := h.brandSetup.Propose(r.Context(), setupActor(r), r.PathValue("id"), req.Content, req.Reason)
	h.answerSetup(w, r, http.StatusCreated, s, err)
}

// POST /v1/brands/{id}/setup/{setup_id}/approve and /reject
func (h *HTTPHandler) decideBrandSetup(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Note string `json:"note"`
		}
		if !h.isBrandID(w, r) || !decodeSetup(w, r, &req) {
			return
		}
		s, err := h.brandSetup.Decide(r.Context(), setupActor(r), r.PathValue("id"), r.PathValue("setup_id"), approve, req.Note)
		h.answerSetup(w, r, http.StatusOK, s, err)
	}
}

// GET /v1/brands/{id}/selling answers for the tenant of the caller's token.
func (h *HTTPHandler) getBrandSelling(w http.ResponseWriter, r *http.Request) {
	if !h.isBrandID(w, r) {
		return
	}
	c := GetClaims(r.Context())
	if c == nil || !isUUID(c.TenantID) {
		respondMiddlewareError(w, r, http.StatusForbidden, "FORBIDDEN", "The token does not name a tenant.")
		return
	}
	ok, err := h.brandSetup.CanSell(r.Context(), c.TenantID, r.PathValue("id"))
	h.answerSetup(w, r, http.StatusOK, map[string]bool{"can_sell": ok}, err)
}

// POST /v1/brands/{id}/selling
func (h *HTTPHandler) putBrandSelling(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SetupRequired *bool  `json:"setup_required"`
		Reason        string `json:"reason"`
	}
	if !h.isBrandID(w, r) || !decodeSetup(w, r, &req) {
		return
	}
	if req.SetupRequired == nil {
		respondMiddlewareError(w, r, http.StatusBadRequest, "INVALID_INPUT", "setup_required is needed.")
		return
	}
	err := h.brandSetup.SetSelling(r.Context(), setupActor(r), r.PathValue("id"), *req.SetupRequired, req.Reason)
	h.answerSetup(w, r, http.StatusOK, map[string]bool{"setup_required": *req.SetupRequired}, err)
}

// POST /v1/brand-setup-rule
func (h *HTTPHandler) putBrandSetupRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecondPerson *bool  `json:"second_person_required"`
		Reason       string `json:"reason"`
	}
	if !decodeSetup(w, r, &req) {
		return
	}
	if req.SecondPerson == nil {
		respondMiddlewareError(w, r, http.StatusBadRequest, "INVALID_INPUT", "second_person_required is needed.")
		return
	}
	err := h.brandSetup.SetRule(r.Context(), setupActor(r), *req.SecondPerson, req.Reason)
	h.answerSetup(w, r, http.StatusOK, map[string]bool{"second_person_required": *req.SecondPerson}, err)
}

func (h *HTTPHandler) isBrandID(w http.ResponseWriter, r *http.Request) bool {
	if isUUID(r.PathValue("id")) {
		return true
	}
	respondMiddlewareError(w, r, http.StatusNotFound, "NOT_FOUND", dom.ErrBrandNotFound.Error())
	return false
}

func decodeSetup(w http.ResponseWriter, r *http.Request, into any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		respondMiddlewareError(w, r, http.StatusBadRequest, "INVALID_INPUT", "The body could not be read: "+err.Error())
		return false
	}
	return true
}

func (h *HTTPHandler) answerSetup(w http.ResponseWriter, r *http.Request, status int, data any, err error) {
	var invalid dom.Invalid
	switch {
	case err == nil:
		h.respondJSON(w, status, data)
	case errors.As(err, &invalid):
		respondMiddlewareError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, dom.ErrBrandNotFound), errors.Is(err, dom.ErrNotFound):
		respondMiddlewareError(w, r, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, dom.ErrOpenProposal), errors.Is(err, dom.ErrDecided):
		respondMiddlewareError(w, r, http.StatusConflict, "STATE_CONFLICT", err.Error())
	case errors.Is(err, dom.ErrSecondPerson):
		respondMiddlewareError(w, r, http.StatusForbidden, "SECOND_PERSON_REQUIRED", err.Error())
	default:
		h.logger.Error("brand setup failed", slog.String("error", err.Error()))
		respondMiddlewareError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "The brand setup could not be read or saved.")
	}
}
