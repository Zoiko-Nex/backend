package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"zoikonex/order-management-provisioning/internal/domain/fulfilmentroute"
	"zoikonex/order-management-provisioning/internal/domain/manualtask"
	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	ucmanual "zoikonex/order-management-provisioning/internal/usecase/manualtask"
)

// WithManualTasks attaches the manual fulfilment queue. Without it the
// /v1/manual-tasks routes answer 503.
func (h *HTTPHandler) WithManualTasks(uc ucmanual.Usecase) *HTTPHandler {
	h.manualUC = uc
	return h
}

type manualTaskActionResponse struct {
	Action     string    `json:"action"`
	FromStatus string    `json:"from_status,omitempty"`
	ToStatus   string    `json:"to_status"`
	Actor      string    `json:"actor"`
	Reason     string    `json:"reason,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

type manualTaskResponse struct {
	ID                string                     `json:"id"`
	BrandID           string                     `json:"brand_id"`
	OrderID           string                     `json:"order_id"`
	ProvisioningID    string                     `json:"provisioning_id"`
	SupplierCode      string                     `json:"supplier_code"`
	TaskType          string                     `json:"task_type"`
	Status            string                     `json:"status"`
	AssignedTo        string                     `json:"assigned_to,omitempty"`
	ClaimedAt         *time.Time                 `json:"claimed_at,omitempty"`
	ResolvedBy        string                     `json:"resolved_by,omitempty"`
	ResolvedAt        *time.Time                 `json:"resolved_at,omitempty"`
	ResolutionReason  string                     `json:"resolution_reason,omitempty"`
	ProviderReference string                     `json:"provider_reference,omitempty"`
	NetworkIdentity   string                     `json:"network_identity,omitempty"`
	OperatorNotes     string                     `json:"operator_notes,omitempty"`
	EvidenceID        string                     `json:"evidence_id,omitempty"`
	Version           int                        `json:"version"`
	CreatedAt         time.Time                  `json:"created_at"`
	UpdatedAt         time.Time                  `json:"updated_at"`
	Actions           []manualTaskActionResponse `json:"actions,omitempty"`
}

func toManualTaskResponse(t *manualtask.Task) manualTaskResponse {
	return manualTaskResponse{
		ID: t.TaskID, BrandID: t.BrandID, OrderID: t.OrderID, ProvisioningID: t.ProvisioningID,
		SupplierCode: t.SupplierCode, TaskType: t.TaskType, Status: t.Status,
		AssignedTo: t.AssignedTo, ClaimedAt: t.ClaimedAt,
		ResolvedBy: t.ResolvedBy, ResolvedAt: t.ResolvedAt, ResolutionReason: t.ResolutionReason,
		ProviderReference: t.ProviderReference, NetworkIdentity: t.NetworkIdentity,
		OperatorNotes: t.OperatorNotes, EvidenceID: t.EvidenceID, Version: t.Version,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
}

func toManualTaskList(tasks []*manualtask.Task) []manualTaskResponse {
	out := make([]manualTaskResponse, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, toManualTaskResponse(t))
	}
	return out
}

// manualScope is the caller's tenant and brand from the verified token.
func manualScope(r *http.Request) ucmanual.Scope {
	return ucmanual.Scope{TenantID: GetTenantID(r.Context()), BrandID: GetBrandID(r.Context())}
}

// operatorOf is the verified JWT subject: the operator recorded on the task,
// its audit trail and its evidence. RequirePermission has already refused a
// token without one.
func operatorOf(r *http.Request) string {
	if c := GetClaims(r.Context()); c != nil {
		return c.Sub
	}
	return ""
}

func (h *HTTPHandler) manualAvailable(w http.ResponseWriter, r *http.Request) bool {
	if h.manualUC == nil {
		writeErrorReq(w, r, http.StatusServiceUnavailable, "MANUAL_QUEUE_UNAVAILABLE", "The manual fulfilment queue is not configured.")
		return false
	}
	return true
}

// decodeOptionalJSON decodes a JSON body if there is one. An empty body is
// allowed (release and claim carry no required fields).
func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	err := json.NewDecoder(r.Body).Decode(dst)
	if err == nil || errors.Is(err, io.EOF) {
		return true
	}
	writeErrorReq(w, r, http.StatusBadRequest, "INVALID_JSON", "Request body is not valid JSON.")
	return false
}

// respondManualTaskError maps queue errors onto the platform error envelope.
// Anything outside the caller's tenant or brand is a 404, the same as a task
// that does not exist.
func respondManualTaskError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ucmanual.ErrTaskNotFound):
		writeErrorReq(w, r, http.StatusNotFound, "NOT_FOUND", "Manual task not found.")
	case errors.Is(err, manualtask.ErrMissingTenantID):
		writeErrorReq(w, r, http.StatusBadRequest, "INVALID_INPUT", "Missing tenant identity.")
	case errors.Is(err, manualtask.ErrNotAssignee):
		writeErrorReq(w, r, http.StatusForbidden, "TASK_ASSIGNED_TO_ANOTHER_OPERATOR", err.Error())
	case errors.Is(err, manualtask.ErrInvalidTransition):
		writeErrorReq(w, r, http.StatusConflict, "TASK_STATE_CONFLICT", err.Error())
	case errors.Is(err, manualtask.ErrVersionConflict),
		errors.Is(err, order.ErrVersionConflict),
		errors.Is(err, provisioning.ErrVersionConflict):
		writeErrorReq(w, r, http.StatusConflict, "CONCURRENT_MODIFICATION",
			"The task, provisioning record or order changed concurrently. Reload and retry.")
	case errors.Is(err, ucmanual.ErrProvisioningNotInProgress),
		errors.Is(err, ucmanual.ErrOrderNotProvisioning),
		errors.Is(err, ucmanual.ErrInconsistentTask):
		writeErrorReq(w, r, http.StatusConflict, "FULFILMENT_STATE_CONFLICT", err.Error())
	case errors.Is(err, ucmanual.ErrEvidenceUnavailable):
		// The cause is logged by the transport, not echoed: it can describe
		// internal infrastructure.
		writeErrorReq(w, r, http.StatusServiceUnavailable, "EVIDENCE_UNAVAILABLE",
			"The Evidence Ledger could not record the completion. Nothing was changed; retry later.")
	case errors.Is(err, manualtask.ErrInvalidProviderRef),
		errors.Is(err, manualtask.ErrInvalidNetworkID),
		errors.Is(err, manualtask.ErrMissingNetworkID),
		errors.Is(err, manualtask.ErrInvalidNotes),
		errors.Is(err, manualtask.ErrMissingReason),
		errors.Is(err, manualtask.ErrInvalidReason),
		errors.Is(err, manualtask.ErrInvalidSupplierCode),
		errors.Is(err, manualtask.ErrMissingOperator):
		writeErrorReq(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", err.Error())
	default:
		writeErrorReq(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
	}
}

// GET /v1/manual-tasks?status=&supplier_code=&limit=&offset=
func (h *HTTPHandler) ListManualTasks(w http.ResponseWriter, r *http.Request) {
	if !h.manualAvailable(w, r) {
		return
	}
	q := r.URL.Query()
	status := q.Get("status")
	if status != "" && !manualtask.ValidStatus(status) {
		writeErrorReq(w, r, http.StatusBadRequest, "INVALID_INPUT", "status must be one of OPEN, CLAIMED, COMPLETED, FAILED, CANCELLED.")
		return
	}
	supplier := q.Get("supplier_code")
	if supplier != "" && !provisioning.ValidSupplierCode(supplier) {
		writeErrorReq(w, r, http.StatusBadRequest, "INVALID_INPUT", manualtask.ErrInvalidSupplierCode.Error())
		return
	}
	limit, offset := parsePagination(r)
	tasks, err := h.manualUC.List(r.Context(), manualScope(r), status, supplier, limit, offset)
	if err != nil {
		respondManualTaskError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"items": toManualTaskList(tasks), "limit": limit, "offset": offset})
}

// GET /v1/manual-tasks/{id}
func (h *HTTPHandler) GetManualTask(w http.ResponseWriter, r *http.Request) {
	if !h.manualAvailable(w, r) {
		return
	}
	d, err := h.manualUC.Get(r.Context(), manualScope(r), r.PathValue("id"))
	if err != nil {
		respondManualTaskError(w, r, err)
		return
	}
	resp := toManualTaskResponse(d.Task)
	for _, a := range d.Actions {
		resp.Actions = append(resp.Actions, manualTaskActionResponse{
			Action: a.Action, FromStatus: a.FromStatus, ToStatus: a.ToStatus,
			Actor: a.Actor, Reason: a.Reason, CreatedAt: a.CreatedAt,
		})
	}
	respondJSON(w, http.StatusOK, resp)
}

// GET /v1/orders/{id}/manual-tasks
func (h *HTTPHandler) ListOrderManualTasks(w http.ResponseWriter, r *http.Request) {
	if !h.manualAvailable(w, r) {
		return
	}
	tasks, err := h.manualUC.ListByOrder(r.Context(), manualScope(r), r.PathValue("id"))
	if err != nil {
		respondManualTaskError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"items": toManualTaskList(tasks)})
}

// POST /v1/manual-tasks/{id}/claim
func (h *HTTPHandler) ClaimManualTask(w http.ResponseWriter, r *http.Request) {
	if !h.manualAvailable(w, r) {
		return
	}
	t, err := h.manualUC.Claim(r.Context(), manualScope(r), r.PathValue("id"), operatorOf(r))
	if err != nil {
		respondManualTaskError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, toManualTaskResponse(t))
}

// POST /v1/manual-tasks/{id}/release  {"reason": "..."} (optional)
func (h *HTTPHandler) ReleaseManualTask(w http.ResponseWriter, r *http.Request) {
	if !h.manualAvailable(w, r) {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return
	}
	t, err := h.manualUC.Release(r.Context(), manualScope(r), r.PathValue("id"), operatorOf(r), req.Reason)
	if err != nil {
		respondManualTaskError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, toManualTaskResponse(t))
}

// POST /v1/manual-tasks/{id}/complete
//
//	{"provider_reference": "BTOPS-123", "network_identity": "447700900123", "operator_notes": "..."}
func (h *HTTPHandler) CompleteManualTask(w http.ResponseWriter, r *http.Request) {
	if !h.manualAvailable(w, r) {
		return
	}
	var req struct {
		ProviderReference string `json:"provider_reference"`
		NetworkIdentity   string `json:"network_identity"`
		OperatorNotes     string `json:"operator_notes"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return
	}
	t, err := h.manualUC.Complete(r.Context(), manualScope(r), r.PathValue("id"), operatorOf(r), ucmanual.CompleteInput{
		ProviderReference: req.ProviderReference,
		NetworkIdentity:   req.NetworkIdentity,
		OperatorNotes:     req.OperatorNotes,
	})
	if err != nil {
		// Issue #70: the order activation check could not be evaluated.
		if errors.Is(err, fulfilmentroute.ErrRoutingUnavailable) && respondRoutingError(w, r, err) {
			return
		}
		respondManualTaskError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, toManualTaskResponse(t))
}

// POST /v1/manual-tasks/{id}/fail  {"reason": "...", "operator_notes": "..."}
func (h *HTTPHandler) FailManualTask(w http.ResponseWriter, r *http.Request) {
	if !h.manualAvailable(w, r) {
		return
	}
	var req struct {
		Reason        string `json:"reason"`
		OperatorNotes string `json:"operator_notes"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return
	}
	t, err := h.manualUC.Fail(r.Context(), manualScope(r), r.PathValue("id"), operatorOf(r), req.Reason, req.OperatorNotes)
	if err != nil {
		respondManualTaskError(w, r, err)
		return
	}
	respondJSON(w, http.StatusOK, toManualTaskResponse(t))
}

// respondTransitionError maps errors from the generic order and provisioning
// transitions (PATCH /v1/orders/{id}, PATCH /v1/provisioning/{id},
// POST /v1/provisioning). It reports whether it wrote a response; anything else
// keeps the existing 422.
func respondTransitionError(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case errors.Is(err, manualtask.ErrManualFulfilmentRequired):
		writeErrorReq(w, r, http.StatusConflict, "MANUAL_FULFILMENT_REQUIRED", err.Error())
	case errors.Is(err, manualtask.ErrManualQueueUnavailable):
		writeErrorReq(w, r, http.StatusServiceUnavailable, "MANUAL_QUEUE_UNAVAILABLE", err.Error())
	case errors.Is(err, order.ErrVersionConflict),
		errors.Is(err, provisioning.ErrVersionConflict),
		errors.Is(err, manualtask.ErrVersionConflict):
		writeErrorReq(w, r, http.StatusConflict, "CONCURRENT_MODIFICATION",
			"The record changed concurrently. Reload and retry.")
	case errors.Is(err, ucmanual.ErrOrderNotProvisioning):
		writeErrorReq(w, r, http.StatusConflict, "FULFILMENT_STATE_CONFLICT", err.Error())
	default:
		return false
	}
	return true
}
