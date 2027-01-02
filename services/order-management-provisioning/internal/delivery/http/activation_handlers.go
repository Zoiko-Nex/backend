package http

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	domain "zoikonex/order-management-provisioning/internal/domain/activation"
	ucactivation "zoikonex/order-management-provisioning/internal/usecase/activation"
	ucorder "zoikonex/order-management-provisioning/internal/usecase/order"
)

// Retail order activation (approved 2026-12-18) and the SIM inventory it
// draws on. Tenant and brand come only from the verified credential.

// WithActivations attaches the retail order activation saga. Without it the
// routes answer 503.
func (h *HTTPHandler) WithActivations(uc *ucactivation.Usecase) *HTTPHandler {
	h.activationUC = uc
	return h
}

const maxActivationBody = 1 << 20

// machineIdentityType is identity-tenancy's identity_type for a service
// account token (client_credentials).
const machineIdentityType = "Machine"

// orderActivationResponse is the normalised status a retail website reads.
// The ICCID is the customer's own SIM and the MSISDN their new number: both
// are returned to the brand that ordered them.
type orderActivationResponse struct {
	ID                     string     `json:"id"`
	ExternalOrderReference string     `json:"external_order_reference"`
	Status                 string     `json:"status"`
	OrderID                string     `json:"order_id"`
	ProvisioningID         string     `json:"provisioning_id"`
	SIMType                string     `json:"sim_type"`
	ICCID                  string     `json:"iccid,omitempty"`
	MSISDN                 string     `json:"msisdn,omitempty"`
	ProviderStatus         string     `json:"provider_status,omitempty"`
	ProviderReference      string     `json:"provider_reference,omitempty"`
	ConfirmedBy            string     `json:"confirmed_by,omitempty"`
	FailureCode            string     `json:"failure_code,omitempty"`
	FailureReason          string     `json:"failure_reason,omitempty"`
	NextCheckAt            *time.Time `json:"next_check_at,omitempty"`
	SubmittedAt            *time.Time `json:"submitted_at,omitempty"`
	ConfirmedAt            *time.Time `json:"confirmed_at,omitempty"`
	CreatedAt              time.Time  `json:"created_at"`
	UpdatedAt              time.Time  `json:"updated_at"`
}

func toActivationResponse(a *domain.Activation) orderActivationResponse {
	out := orderActivationResponse{
		ID: a.ActivationID, ExternalOrderReference: a.ExternalOrderReference, Status: a.Status,
		OrderID: a.OrderID, ProvisioningID: a.ProvisioningID, SIMType: a.SIMType, ICCID: a.ICCID,
		ProviderStatus: a.ProviderStatus, ProviderReference: a.ProviderTransactionID,
		FailureCode: a.FailureCode, SubmittedAt: a.SubmittedAt, ConfirmedAt: a.ConfirmedAt,
		CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
	}
	if a.Status == domain.StatusActive {
		out.MSISDN, out.ConfirmedBy = a.MSISDN, a.ConfirmedBy
	}
	if a.Status == domain.StatusFailed {
		out.FailureReason = a.FailureReason
	}
	if !a.Terminal() {
		next := a.NextCheckAt
		out.NextCheckAt = &next
	}
	return out
}

func (h *HTTPHandler) activationsReady(w http.ResponseWriter, r *http.Request) bool {
	if h.activationUC == nil {
		writeErrorReq(w, r, http.StatusServiceUnavailable, "ACTIVATION_UNAVAILABLE",
			"Retail order activation is not configured on this deployment.")
		return false
	}
	return true
}

// SubmitOrderActivation godoc
// POST /v1/order-activations
//
// Accepts an authorised retail order for activation. 201 when created, 200 when
// the same order (same external_order_reference and body) was already
// submitted — never a second activation. The answer is the current status;
// ACTIVE only on provider evidence.
func (h *HTTPHandler) SubmitOrderActivation(w http.ResponseWriter, r *http.Request) {
	if !h.activationsReady(w, r) {
		return
	}
	// Only the brand's server, with its own machine credential, may say an
	// order is paid for. A token issued to a person (and so possibly held by
	// a browser) is refused, whatever its roles.
	if claims := GetClaims(r.Context()); claims == nil || claims.IdentityType != machineIdentityType {
		writeErrorReq(w, r, http.StatusForbidden, "MACHINE_CREDENTIAL_REQUIRED",
			"Order activation is server-to-server: use the brand's machine credential (client_credentials).")
		return
	}
	var req ucactivation.SubmitRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, maxActivationBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeErrorReq(w, r, http.StatusBadRequest, "INVALID_JSON", "Request body is not valid JSON for an order activation.")
		return
	}
	req.TenantID, req.BrandID = GetTenantID(r.Context()), GetBrandID(r.Context())
	req.CorrelationID = GetCorrelationID(r.Context())
	a, created, err := h.activationUC.Submit(r.Context(), req)
	if err != nil {
		h.respondActivationError(w, r, err)
		return
	}
	code := http.StatusOK
	if created {
		code = http.StatusCreated
	}
	respondJSON(w, code, toActivationResponse(a))
}

// GetOrderActivation godoc
// GET /v1/order-activations/{id}
func (h *HTTPHandler) GetOrderActivation(w http.ResponseWriter, r *http.Request) {
	if !h.activationsReady(w, r) {
		return
	}
	a, err := h.activationUC.Get(r.Context(), GetTenantID(r.Context()), GetBrandID(r.Context()), r.PathValue("id"))
	if err != nil {
		h.respondActivationError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, toActivationResponse(a))
}

// FindOrderActivation godoc
// GET /v1/order-activations?external_order_reference=...
//
// The recovery path for a website that lost a response.
func (h *HTTPHandler) FindOrderActivation(w http.ResponseWriter, r *http.Request) {
	if !h.activationsReady(w, r) {
		return
	}
	ref := r.URL.Query().Get("external_order_reference")
	if ref == "" {
		writeErrorReq(w, r, http.StatusBadRequest, "INVALID_INPUT", "external_order_reference is required.")
		return
	}
	a, err := h.activationUC.GetByExternalReference(r.Context(), GetTenantID(r.Context()), GetBrandID(r.Context()), ref)
	if err != nil {
		h.respondActivationError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, toActivationResponse(a))
}

type simImportItem struct {
	ICCID   string `json:"iccid"`
	SIMType string `json:"sim_type"`
	EID     string `json:"eid,omitempty"`
}

// ImportSIMs godoc
// POST /v1/sim-inventory/imports  (scope order:sim-inventory)
//
// Stages an approved MVNO-C export for the caller's brand. SIMs arrive
// UNVERIFIED and are never reserved until verified.
func (h *HTTPHandler) ImportSIMs(w http.ResponseWriter, r *http.Request) {
	if !h.activationsReady(w, r) {
		return
	}
	var body struct {
		BatchReference   string          `json:"batch_reference"`
		JurisdictionCode string          `json:"jurisdiction_code,omitempty"`
		SIMs             []simImportItem `json:"sims"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4*maxActivationBody)).Decode(&body); err != nil {
		writeErrorReq(w, r, http.StatusBadRequest, "INVALID_JSON", "Request body is not valid JSON for a SIM import.")
		return
	}
	sims := make([]domain.InventorySIM, len(body.SIMs))
	for i, s := range body.SIMs {
		sims[i] = domain.InventorySIM{ICCID: s.ICCID, SIMType: s.SIMType, EID: s.EID}
	}
	out, err := h.activationUC.ImportSIMs(r.Context(), GetTenantID(r.Context()), GetBrandID(r.Context()),
		body.BatchReference, body.JurisdictionCode, sims)
	if err != nil {
		h.respondActivationError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, out)
}

// RecordSIMVerifications godoc
// POST /v1/sim-inventory/verifications  (scope order:sim-inventory)
//
// Records the carrier check of each ICCID, with its evidence reference. Only
// VERIFIED SIMs become reservable.
func (h *HTTPHandler) RecordSIMVerifications(w http.ResponseWriter, r *http.Request) {
	if !h.activationsReady(w, r) {
		return
	}
	var body struct {
		Verifications []struct {
			ICCID             string `json:"iccid"`
			Result            string `json:"result"`
			EvidenceReference string `json:"evidence_reference"`
		} `json:"verifications"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4*maxActivationBody)).Decode(&body); err != nil {
		writeErrorReq(w, r, http.StatusBadRequest, "INVALID_JSON", "Request body is not valid JSON for SIM verifications.")
		return
	}
	vs := make([]domain.SIMVerification, len(body.Verifications))
	for i, v := range body.Verifications {
		vs[i] = domain.SIMVerification{ICCID: v.ICCID, Result: v.Result, Reference: v.EvidenceReference}
	}
	out, err := h.activationUC.RecordVerifications(r.Context(), GetTenantID(r.Context()), GetBrandID(r.Context()), vs)
	if err != nil {
		h.respondActivationError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, out)
}

// ScopeFigures lets a platform service read a brand's totals.
const ScopeFigures = "platform:order:figures"

// GetOrderFigures answers GET /v1/order-figures?brand_id=&from=&to=: counts only,
// no customer's own data.
func (h *HTTPHandler) GetOrderFigures(w http.ResponseWriter, r *http.Request) {
	if !h.activationsReady(w, r) {
		return
	}
	q := r.URL.Query()
	brand := q.Get("brand_id")
	if brand == "" {
		brand = GetBrandID(r.Context())
	}
	if uuid.Validate(brand) != nil {
		writeErrorReq(w, r, http.StatusBadRequest, "INVALID_INPUT", "brand_id must be a UUID.")
		return
	}
	f, err := h.activationUC.Figures(r.Context(), GetTenantID(r.Context()), brand, q.Get("from"), q.Get("to"))
	if err != nil {
		h.respondActivationError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, f)
}

// GetSIMInventorySummary godoc
// GET /v1/sim-inventory/summary  (scope order:sim-inventory)
func (h *HTTPHandler) GetSIMInventorySummary(w http.ResponseWriter, r *http.Request) {
	if !h.activationsReady(w, r) {
		return
	}
	out, err := h.activationUC.InventorySummary(r.Context(), GetTenantID(r.Context()), GetBrandID(r.Context()))
	if err != nil {
		h.respondActivationError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"summary": out})
}

func (h *HTTPHandler) respondActivationError(w http.ResponseWriter, r *http.Request, err error) {
	var verr *ucactivation.ValidationError
	switch {
	case errors.As(err, &verr):
		writeErrorReq(w, r, http.StatusBadRequest, "INVALID_INPUT", verr.Error())
	case errors.Is(err, domain.ErrNotFound):
		writeErrorReq(w, r, http.StatusNotFound, "NOT_FOUND", domain.ErrNotFound.Error())
	case errors.Is(err, domain.ErrBrandRequired):
		writeErrorReq(w, r, http.StatusForbidden, "BRAND_REQUIRED", domain.ErrBrandRequired.Error())
	case errors.Is(err, domain.ErrExternalReferenceConflict):
		writeErrorReq(w, r, http.StatusConflict, "EXTERNAL_REFERENCE_CONFLICT", domain.ErrExternalReferenceConflict.Error())
	case errors.Is(err, domain.ErrPaymentMissing):
		writeErrorReq(w, r, http.StatusUnprocessableEntity, "PAYMENT_NOT_AUTHORIZED", domain.ErrPaymentMissing.Error())
	case errors.Is(err, domain.ErrPaymentReferenceReused):
		writeErrorReq(w, r, http.StatusConflict, "PAYMENT_REFERENCE_REUSED", domain.ErrPaymentReferenceReused.Error())
	case errors.Is(err, domain.ErrPaymentMismatch):
		writeErrorReq(w, r, http.StatusUnprocessableEntity, "PAYMENT_AMOUNT_MISMATCH", err.Error())
	case errors.Is(err, domain.ErrPlanMapping):
		writeErrorReq(w, r, http.StatusUnprocessableEntity, "PLAN_MAPPING_INVALID", err.Error())
	case errors.Is(err, domain.ErrNoSIMAvailable):
		writeErrorReq(w, r, http.StatusConflict, "NO_SIM_AVAILABLE", domain.ErrNoSIMAvailable.Error())
	case errors.Is(err, domain.ErrSIMNotAvailable):
		writeErrorReq(w, r, http.StatusConflict, "SIM_NOT_AVAILABLE", domain.ErrSIMNotAvailable.Error())
	case errors.Is(err, domain.ErrUnavailable):
		writeErrorReq(w, r, http.StatusServiceUnavailable, "ACTIVATION_UNAVAILABLE", domain.ErrUnavailable.Error())
	// Issue #230: carrier-code verification. Fixed messages: no code, provider
	// value or dependency detail is echoed.
	case errors.Is(err, domain.ErrCarrierCodesNotVerified):
		writeErrorReq(w, r, http.StatusUnprocessableEntity, "PRODUCT_CARRIER_CODES_NOT_VERIFIED", domain.ErrCarrierCodesNotVerified.Error())
	case errors.Is(err, domain.ErrProviderMappingMismatch):
		writeErrorReq(w, r, http.StatusUnprocessableEntity, "PROVIDER_MAPPING_MISMATCH", domain.ErrProviderMappingMismatch.Error())
	case errors.Is(err, domain.ErrProviderBillingUnverifiable):
		writeErrorReq(w, r, http.StatusUnprocessableEntity, "PROVIDER_BILLING_UNVERIFIABLE", domain.ErrProviderBillingUnverifiable.Error())
	case errors.Is(err, domain.ErrCarrierVerificationUnavailable):
		writeErrorReq(w, r, http.StatusServiceUnavailable, "CARRIER_VERIFICATION_UNAVAILABLE", domain.ErrCarrierVerificationUnavailable.Error())
	case errors.Is(err, ucorder.ErrCustomerAccountNotOwned):
		writeErrorReq(w, r, http.StatusUnprocessableEntity, "CUSTOMER_ACCOUNT_NOT_OWNED", ucorder.ErrCustomerAccountNotOwned.Error())
	case errors.Is(err, ucorder.ErrOwnershipLookupUnavailable):
		writeErrorReq(w, r, http.StatusServiceUnavailable, "OWNERSHIP_LOOKUP_UNAVAILABLE", ucorder.ErrOwnershipLookupUnavailable.Error())
	default:
		if respondRoutingError(w, r, err) {
			return
		}
		slog.ErrorContext(r.Context(), "order activation failed", slog.String("error", err.Error()))
		writeErrorReq(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "The order activation could not be processed.")
	}
}

// ListActiveLines godoc
// GET /v1/order-activations/active?cursor=&page_size=  (scope order)
//
// The tenant's live lines (ACTIVE activations) with the plan each is billed
// on, for reconciliation against the carrier. Read-only.
func (h *HTTPHandler) ListActiveLines(w http.ResponseWriter, r *http.Request) {
	if !h.activationsReady(w, r) {
		return
	}
	size, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
	list, next, err := h.activationUC.ActiveLines(r.Context(), GetTenantID(r.Context()), r.URL.Query().Get("cursor"), size)
	if err != nil {
		h.respondActivationError(w, r, err)
		return
	}
	out := make([]map[string]any, 0, len(list))
	for _, a := range list {
		out = append(out, map[string]any{
			"activation_id": a.ActivationID, "brand_id": a.BrandID, "msisdn": a.MSISDN, "iccid": a.ICCID,
			"plan_reference": a.PlanReference, "confirmed_at": a.ConfirmedAt,
		})
	}
	respondJSON(w, http.StatusOK, map[string]any{"data": out, "next_cursor": next})
}
