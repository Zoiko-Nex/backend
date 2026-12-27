package http

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"zoikonex/integration-ecosystem/internal/delivery/http/mapper"
	domcap "zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	dominv "zoikonex/integration-ecosystem/internal/domain/invocation"
	capabilityUC "zoikonex/integration-ecosystem/internal/usecase/capability"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
	webhookUC "zoikonex/integration-ecosystem/internal/usecase/webhook"
)

// maxInvokeBody bounds a caller-supplied provider payload.
const maxInvokeBody = 1 << 20 // 1 MiB

// The outbound gateway and the webhook subsystem each depend on a secret
// (VAULT_ADDR / WEBHOOK_SECRET_ENC_KEY) that predates neither. When one is absent
// its usecase is left nil at wiring time and only its own routes answer 503 —
// the connector registry and the DLQ, which have been in production for months,
// keep working. Refusing to boot instead would turn a missing feature into an
// outage.

func (h *HTTPHandler) gatewayReady(w http.ResponseWriter, r *http.Request) bool {
	if h.invocationUsecase == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "GATEWAY_NOT_CONFIGURED",
			"Outbound connector invocation is not configured on this deployment: set VAULT_ADDR (or ALLOW_DEV_CREDENTIALS for local development).")
		return false
	}
	return true
}

func (h *HTTPHandler) webhooksReady(w http.ResponseWriter, r *http.Request) bool {
	if h.webhookUsecase == nil || h.fanoutUsecase == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "WEBHOOKS_NOT_CONFIGURED",
			"Outbound webhooks are not configured on this deployment: set WEBHOOK_SECRET_ENC_KEY (32 bytes, hex or base64).")
		return false
	}
	return true
}

// ─── Capability matrix ────────────────────────────────────────────────────────

// RegisterOperation godoc
// POST /v1/connectors/{id}/operations
func (h *HTTPHandler) RegisterOperation(w http.ResponseWriter, r *http.Request) {
	connectorID := r.PathValue("id")
	if connectorID == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Connector ID is required.")
		return
	}

	var req struct {
		OperationName string            `json:"operation_name"`
		HTTPMethod    string            `json:"http_method"`
		PathTemplate  string            `json:"path_template"`
		StaticHeaders map[string]string `json:"static_headers"`
		TimeoutMs     int               `json:"timeout_ms"`
		IsRetryable   bool              `json:"is_retryable"`
		Description   string            `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}

	op, err := h.capabilityUsecase.Register(r.Context(), capabilityUC.RegisterRequest{
		ConnectorID:   connectorID,
		OperationName: req.OperationName,
		HTTPMethod:    req.HTTPMethod,
		PathTemplate:  req.PathTemplate,
		StaticHeaders: req.StaticHeaders,
		TimeoutMs:     req.TimeoutMs,
		IsRetryable:   req.IsRetryable,
		Description:   req.Description,
		CorrelationID: GetCorrelationID(r.Context()),
	})
	if err != nil {
		h.writeCapabilityError(w, r, "RegisterOperation", err)
		return
	}
	respond(w, http.StatusCreated, mapper.MapOperation(op))
}

// ListOperations godoc
// GET /v1/connectors/{id}/operations
func (h *HTTPHandler) ListOperations(w http.ResponseWriter, r *http.Request) {
	connectorID := r.PathValue("id")
	if connectorID == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Connector ID is required.")
		return
	}
	ops, err := h.capabilityUsecase.List(r.Context(), connectorID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListOperations failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list operations.")
		return
	}
	if ops == nil {
		ops = []domcap.Operation{}
	}
	respond(w, http.StatusOK, map[string]any{"operations": mapper.MapOperations(ops)})
}

// CertifyOperation godoc
// POST /v1/operations/{id}/certify
func (h *HTTPHandler) CertifyOperation(w http.ResponseWriter, r *http.Request) {
	operationID := r.PathValue("id")
	if operationID == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Operation ID is required.")
		return
	}
	var req struct {
		Status       string `json:"status"`
		EvidenceNote string `json:"evidence_note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}

	op, err := h.capabilityUsecase.Certify(r.Context(), operationID, req.Status, ActorFromContext(r.Context()), req.EvidenceNote)
	if err != nil {
		h.writeCapabilityError(w, r, "CertifyOperation", err)
		return
	}
	respond(w, http.StatusOK, mapper.MapOperation(op))
}

// SetOperationCompletionDeadline godoc
// PUT /v1/operations/{id}/completion-deadline
//
// Body {"completion_deadline_seconds": 600} sets it; null clears it. The value
// must be the provider's stated completion time for the operation: it decides
// when reconciliation reports a PENDING write as lost (P1).
func (h *HTTPHandler) SetOperationCompletionDeadline(w http.ResponseWriter, r *http.Request) {
	operationID := r.PathValue("id")
	if operationID == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Operation ID is required.")
		return
	}
	var req struct {
		// A pointer distinguishes an explicit null (clear) from a missing field,
		// which is refused rather than read as "clear".
		CompletionDeadlineSeconds *int `json:"completion_deadline_seconds"`
	}
	raw := map[string]json.RawMessage{}
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	value, ok := raw["completion_deadline_seconds"]
	if !ok {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT",
			"completion_deadline_seconds is required (a positive number of seconds, or null to clear it).")
		return
	}
	if err := json.Unmarshal(value, &req.CompletionDeadlineSeconds); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", domcap.ErrInvalidDeadline.Error())
		return
	}

	op, err := h.capabilityUsecase.SetCompletionDeadline(r.Context(), operationID, req.CompletionDeadlineSeconds, ActorFromContext(r.Context()))
	if err != nil {
		h.writeCapabilityError(w, r, "SetOperationCompletionDeadline", err)
		return
	}
	respond(w, http.StatusOK, mapper.MapOperation(op))
}

// DeleteOperation godoc
// DELETE /v1/operations/{id}
func (h *HTTPHandler) DeleteOperation(w http.ResponseWriter, r *http.Request) {
	operationID := r.PathValue("id")
	if operationID == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Operation ID is required.")
		return
	}
	if err := h.capabilityUsecase.Delete(r.Context(), operationID); err != nil {
		h.writeCapabilityError(w, r, "DeleteOperation", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPHandler) writeCapabilityError(w http.ResponseWriter, r *http.Request, op string, err error) {
	switch {
	case errors.Is(err, capabilityUC.ErrConnectorNotFound), errors.Is(err, capabilityUC.ErrOperationNotFound):
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, capabilityUC.ErrTestEvidenceRequired):
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "TEST_EVIDENCE_REQUIRED", err.Error())
	case errors.Is(err, domcap.ErrInvalidPathTemplate), errors.Is(err, domcap.ErrInvalidHTTPMethod),
		errors.Is(err, domcap.ErrOperationNameRequired), errors.Is(err, domcap.ErrInvalidDeadline):
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	default:
		h.logger.ErrorContext(r.Context(), op+" failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error())
	}
}

// ─── Outbound invocation ──────────────────────────────────────────────────────

// InvokeConnector godoc
// POST /v1/connectors/{id}/invoke
//
// The single entry point that lets a caller reach a third-party provider through
// ZoikoNex. Note what the request body does NOT contain: no URL, no host, no
// method. Those come from the registered operation, which is why this cannot be
// used as an open proxy.
func (h *HTTPHandler) InvokeConnector(w http.ResponseWriter, r *http.Request) {
	if !h.gatewayReady(w, r) {
		return
	}
	connectorID := r.PathValue("id")
	if connectorID == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Connector ID is required.")
		return
	}

	var req struct {
		Operation  string            `json:"operation"`
		PathParams map[string]string `json:"path_params"`
		Query      map[string]string `json:"query"`
		Headers    map[string]string `json:"headers"`
		Payload    json.RawMessage   `json:"payload"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxInvokeBody))
	if err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Could not read request body.")
		return
	}
	if err := json.Unmarshal(body, &req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	if req.Operation == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "operation is required.")
		return
	}

	result, err := h.invocationUsecase.Invoke(r.Context(), invocationUC.Request{
		ConnectorID:    connectorID,
		Operation:      req.Operation,
		PathParams:     req.PathParams,
		Query:          req.Query,
		Headers:        req.Headers,
		Body:           req.Payload,
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
	})
	if result != nil && result.Replayed {
		// The recorded answer to an earlier request with this key; nothing was sent.
		w.Header().Set("Idempotent-Replay", "true")
	}
	if err != nil {
		h.writeInvokeError(w, r, result, err)
		return
	}

	out := invocationBody(result)

	// A provider error is reported with its own status so the caller can react,
	// but as a 502 at our boundary: the call reached us fine, the upstream failed.
	statusCode := invokeStatusCode(result)
	if statusCode >= 300 {
		// §9: every non-2xx carries the error envelope. The invocation fields stay
		// alongside it, because they are what an operator acts on.
		out["code"] = result.Outcome
		out["message"] = invokeMessage(result)
		out["details"] = map[string]any{}
		out["correlation_id"] = GetCorrelationID(r.Context())
		out["retryable"] = result.Retryable
	}
	respond(w, statusCode, out)
}

// invocationBody is what a caller is told about an invocation that reached the
// ledger, whether it ended in a 2xx or not: the success path and every error
// path that has a ledger row share it, so an operator always gets the
// invocation id and outcome to act on.
func invocationBody(result *invocationUC.Result) map[string]any {
	// The provider's body is returned verbatim when it is JSON, so a caller is not
	// forced to double-decode a string. Non-JSON is passed through as a string.
	out := map[string]any{
		"invocation_id": result.InvocationID,
		"provider":      result.Provider,
		"status":        result.Status,
		"outcome":       result.Outcome,
		"attempts":      result.Attempts,
		"duration_ms":   result.DurationMs,
	}
	if result.DLQID != "" {
		out["dlq_id"] = result.DLQID
	}
	// What the provider actually said. Without these an operator sees HTTP 200
	// for an activation the carrier refused.
	if result.OutcomeClass != "" {
		out["outcome_class"] = result.OutcomeClass
		out["provider_code"] = result.ProviderCode
		out["provider_message"] = result.ProviderMessage
		out["action_to_fix"] = result.ActionToFix
		out["requires_escalation"] = result.RequiresEscalation
		if len(result.WarningCodes) > 0 {
			out["warning_codes"] = result.WarningCodes
		}
	}
	if result.ProviderTransactionID != "" {
		out["provider_transaction_id"] = result.ProviderTransactionID
	}
	if len(result.Body) > 0 {
		if json.Valid(result.Body) {
			out["response"] = json.RawMessage(result.Body)
		} else {
			out["response_text"] = string(result.Body)
		}
	}
	if len(result.Headers) > 0 {
		out["response_headers"] = result.Headers
	}

	if result.UAT {
		out["uat"] = true
	}
	return out
}

// invokeMessage is the envelope message for a failed invocation.
func invokeMessage(result *invocationUC.Result) string {
	parts := []string{}
	if result.ProviderCode != "" {
		parts = append(parts, result.ProviderCode)
	}
	if result.ProviderMessage != "" {
		parts = append(parts, result.ProviderMessage)
	}
	if len(parts) == 0 {
		return result.Provider + " call ended " + result.Outcome
	}
	return strings.Join(parts, " ")
}

// invokeStatusCode maps an invocation to our own HTTP status. The body's
// outcome is authoritative; the status keeps a generic client from reading a
// refused activation as a 200.
func invokeStatusCode(result *invocationUC.Result) int {
	switch result.Outcome {
	case dominv.OutcomePending:
		// Accepted by the provider, completed later by callback or status query.
		return http.StatusAccepted
	case dominv.OutcomeProviderRejected:
		switch result.OutcomeClass {
		case "RATE_LIMITED":
			// The provider's quota: back off, do not "fix" the request.
			return http.StatusTooManyRequests
		case "IN_PROGRESS_CONFLICT":
			// Another transaction for the subscriber is in flight.
			return http.StatusConflict
		}
		// The provider understood and refused: the request content needs fixing,
		// not the provider. 502 would send an operator looking for an outage.
		return http.StatusUnprocessableEntity
	case dominv.OutcomeOutcomeUnknown:
		return http.StatusBadGateway
	}
	if result.Status == 0 || result.Status >= 400 {
		return http.StatusBadGateway
	}
	return http.StatusOK
}

func (h *HTTPHandler) writeInvokeError(w http.ResponseWriter, r *http.Request, result *invocationUC.Result, err error) {
	invocationID := ""
	if result != nil {
		invocationID = result.InvocationID
	}
	logArgs := []any{slog.String("error", err.Error()), slog.String("invocation_id", invocationID)}

	switch {
	case errors.Is(err, invocationUC.ErrConnectorNotFound):
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "Connector not found.")
	case errors.Is(err, invocationUC.ErrIdempotencyKeyReused):
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "IDEMPOTENCY_KEY_REUSED", err.Error())
	case errors.Is(err, invocationUC.ErrIdempotencyInProgress):
		respondHTTPError(w, r, http.StatusConflict, "IDEMPOTENCY_IN_PROGRESS", err.Error())
	case errors.Is(err, invocationUC.ErrIdempotencyOutcomeUnknown):
		respondHTTPError(w, r, http.StatusConflict, "IDEMPOTENCY_OUTCOME_UNKNOWN", err.Error())
	case errors.Is(err, invocationUC.ErrOperationNotFound):
		respondHTTPError(w, r, http.StatusNotFound, "OPERATION_NOT_REGISTERED", err.Error())
	case errors.Is(err, invocationUC.ErrConnectorInactive), errors.Is(err, invocationUC.ErrNoBaseURL),
		errors.Is(err, invocationUC.ErrInsecureBaseURL):
		respondHTTPError(w, r, http.StatusConflict, "CONNECTOR_NOT_INVOCABLE", err.Error())
	case errors.Is(err, invocationUC.ErrCanonicalGatewayOnly):
		// Broadband writes and qualification: only the canonical gateway applies
		// their write gate, contact resolution and mandatory idempotency key.
		respondHTTPError(w, r, http.StatusForbidden, "CANONICAL_GATEWAY_ONLY", err.Error())
	case errors.Is(err, invocationUC.ErrIdempotencyStoreRequired):
		h.logger.ErrorContext(r.Context(), "InvokeConnector idempotency key store required", logArgs...)
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED", err.Error())
	case errors.Is(err, domcap.ErrNotCertified), errors.Is(err, domcap.ErrOperationRevoked):
		respondHTTPError(w, r, http.StatusForbidden, "NOT_CERTIFIED", err.Error())
	case errors.Is(err, domcap.ErrUnknownPlaceholder), errors.Is(err, domcap.ErrInvalidPathParam):
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, invocationUC.ErrRateLimited):
		// The provider's own limit says how long; our per-process limiter does not.
		retryAfter := 1
		var refusal *guardrail.Refusal
		if errors.As(err, &refusal) && refusal.RetryAfter > 0 {
			retryAfter = int(math.Ceil(refusal.RetryAfter.Seconds()))
		}
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		respondInvokeError(w, r, result, http.StatusTooManyRequests, "RATE_LIMITED", err.Error())
	case errors.Is(err, invocationUC.ErrProviderSuspended):
		// Our breaker or bulkhead refused before dispatch: nothing reached the
		// provider, so unlike a 502 a retry later is safe, writes included.
		respondInvokeError(w, r, result, http.StatusServiceUnavailable, "PROVIDER_SUSPENDED", err.Error())
	case errors.Is(err, guardrail.ErrNotATestSubscriber), errors.Is(err, guardrail.ErrNoSubscriberInCall):
		// UAT on production: the call would have touched a real subscriber.
		respondHTTPError(w, r, http.StatusForbidden, "UAT_SUBSCRIBER_NOT_ALLOWED", err.Error())
	case errors.Is(err, invocationUC.ErrUATUnreadableRequest):
		respondHTTPError(w, r, http.StatusForbidden, "UAT_REQUEST_UNREADABLE", err.Error())
	case errors.Is(err, invocationUC.ErrUATUnverifiableOperation):
		respondHTTPError(w, r, http.StatusForbidden, "UAT_OPERATION_NOT_ALLOWED", err.Error())
	case errors.Is(err, invocationUC.ErrManualChangeOpen):
		respondHTTPError(w, r, http.StatusConflict, "MANUAL_CHANGE_OPEN", err.Error())
	case errors.Is(err, invocationUC.ErrSIMChangeDenied):
		respondHTTPError(w, r, http.StatusForbidden, "SIM_CHANGE_LOCKED", err.Error())
	case errors.Is(err, invocationUC.ErrSIMChangeUnverifiable):
		respondHTTPError(w, r, http.StatusBadRequest, "SIM_CHANGE_UNVERIFIABLE", err.Error())
	case errors.Is(err, invocationUC.ErrSIMChangeCheckUnavailable):
		h.logger.ErrorContext(r.Context(), "InvokeConnector SIM-change check unavailable", logArgs...)
		respondHTTPError(w, r, http.StatusServiceUnavailable, "SIM_CHANGE_CHECK_UNAVAILABLE", err.Error())
	case errors.Is(err, invocationUC.ErrCancellationDenied):
		respondHTTPError(w, r, http.StatusForbidden, "LINE_CANCELLATION_LOCKED", err.Error())
	case errors.Is(err, invocationUC.ErrCancellationUnverifiable):
		respondHTTPError(w, r, http.StatusBadRequest, "LINE_CANCELLATION_UNVERIFIABLE", err.Error())
	case errors.Is(err, invocationUC.ErrCancellationCheckUnavailable):
		h.logger.ErrorContext(r.Context(), "InvokeConnector cancellation check unavailable", logArgs...)
		respondHTTPError(w, r, http.StatusServiceUnavailable, "LINE_CANCELLATION_CHECK_UNAVAILABLE", err.Error())
	case errors.Is(err, guardrail.ErrBrandNotAuthorized):
		respondHTTPError(w, r, http.StatusForbidden, "BRAND_NOT_AUTHORIZED", err.Error())
	case errors.Is(err, invocationUC.ErrGuardrailMisconfigured), errors.Is(err, guardrail.ErrNoHasher):
		h.logger.ErrorContext(r.Context(), "InvokeConnector guardrail misconfigured", logArgs...)
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED", err.Error())
	case errors.Is(err, invocationUC.ErrUnsupportedAuth):
		h.logger.ErrorContext(r.Context(), "InvokeConnector unsupported auth", logArgs...)
		respondHTTPError(w, r, http.StatusNotImplemented, "UNSUPPORTED_AUTH", err.Error())
	default:
		h.logger.ErrorContext(r.Context(), "InvokeConnector failed", logArgs...)
		respondInvokeError(w, r, result, http.StatusBadGateway, "PROVIDER_UNREACHABLE", err.Error())
	}
}

// respondInvokeError writes the error envelope, plus the invocation itself
// when the call reached the ledger. A write that timed out or lost its answer
// may already have been applied by the provider: without the invocation id and
// its OUTCOME_UNKNOWN the console cannot tell the operator to query the
// subscriber before retrying, and a retry risks a second activation.
func respondInvokeError(w http.ResponseWriter, r *http.Request, result *invocationUC.Result, status int, code, msg string) {
	if result == nil || result.InvocationID == "" {
		respondHTTPError(w, r, status, code, msg)
		return
	}
	out := invocationBody(result)
	out["code"] = code
	out["message"] = msg
	out["details"] = map[string]any{}
	out["correlation_id"] = GetCorrelationID(r.Context())
	out["retryable"] = result.Retryable
	respond(w, status, out)
}

// ListInvocations godoc
// GET /v1/invocations?connector_id=&limit=
func (h *HTTPHandler) ListInvocations(w http.ResponseWriter, r *http.Request) {
	if !h.gatewayReady(w, r) {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	records, err := h.invocationUsecase.ListInvocations(r.Context(), r.URL.Query().Get("connector_id"), limit)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListInvocations failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list invocations.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"invocations": mapper.MapInvocations(records)})
}

// GET /v1/sim-change-outcomes?from=&to= (RFC 3339): the carrier outcomes of
// the calling tenant's SIM changes created in [from, to), for the FCC
// SIM-change record (47 CFR 64.2010(h)(8); backend #196).
func (h *HTTPHandler) GetSIMChangeOutcomes(w http.ResponseWriter, r *http.Request) {
	if !h.gatewayReady(w, r) {
		return
	}
	reporter, ok := h.invocationUsecase.(invocationUC.OutcomeReporter)
	if !ok {
		respondHTTPError(w, r, http.StatusNotImplemented, "NOT_AVAILABLE", "SIM-change outcomes are not available in this deployment.")
		return
	}
	from, err1 := time.Parse(time.RFC3339, r.URL.Query().Get("from"))
	to, err2 := time.Parse(time.RFC3339, r.URL.Query().Get("to"))
	if err1 != nil || err2 != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "from and to are required, as RFC 3339 times.")
		return
	}
	out, err := reporter.SIMChangeOutcomes(r.Context(), from, to)
	switch {
	case errors.Is(err, invocationUC.ErrInvalidPeriod):
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case err != nil:
		h.logger.ErrorContext(r.Context(), "SIMChangeOutcomes failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to read SIM-change outcomes.")
	default:
		respond(w, http.StatusOK, out)
	}
}

// ─── Webhook hub (TMF688-style) ───────────────────────────────────────────────

// RegisterHub godoc
// POST /v1/hub
func (h *HTTPHandler) RegisterHub(w http.ResponseWriter, r *http.Request) {
	if !h.webhooksReady(w, r) {
		return
	}
	var req struct {
		// TMF688 names these callback/query. Both spellings are accepted so a
		// TMF-conformant client and a plain REST client can both register.
		Callback    string   `json:"callback"`
		CallbackURL string   `json:"callback_url"`
		Query       string   `json:"query"`
		EventTypes  []string `json:"event_types"`
		Description string   `json:"description"`
		// A tenant may bring its own verify token so both sides can be configured
		// from its secret manager. Omitted means the platform generates one.
		VerifyToken string `json:"verify_token"`
		Secret      string `json:"secret"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}

	callback := req.CallbackURL
	if callback == "" {
		callback = req.Callback
	}
	eventTypes := req.EventTypes
	if len(eventTypes) == 0 && req.Query != "" {
		eventTypes = parseTMFQuery(req.Query)
	}

	reg, err := h.webhookUsecase.Register(r.Context(), webhookUC.RegisterRequest{
		TenantID:      GetTenantID(r.Context()),
		BrandID:       GetBrandID(r.Context()),
		CallbackURL:   callback,
		EventTypes:    eventTypes,
		Description:   req.Description,
		Secret:        firstNonEmpty(req.VerifyToken, req.Secret),
		CorrelationID: GetCorrelationID(r.Context()),
	})
	if err != nil {
		h.writeWebhookError(w, r, "RegisterHub", err)
		return
	}

	// The plaintext secret appears here and nowhere else, ever.
	respond(w, http.StatusCreated, map[string]any{
		"subscription_id": reg.Subscription.SubscriptionID,
		"callback_url":    reg.Subscription.CallbackURL,
		"event_types":     reg.Subscription.EventTypes,
		"status":          reg.Subscription.Status,
		"signing_secret":  reg.Secret,
		"signature_header": map[string]string{
			"name":   "X-ZoikoNex-Signature",
			"format": "t=<unix>,v1=<hex hmac-sha256 of \"<t>.<raw body>\">",
			"note":   "Store this secret now — it is not retrievable later. Verify the timestamp is recent before comparing the digest.",
		},
		"created_at": reg.Subscription.CreatedAt,
	})
}

// ListHub godoc
// GET /v1/hub
func (h *HTTPHandler) ListHub(w http.ResponseWriter, r *http.Request) {
	if !h.webhooksReady(w, r) {
		return
	}
	subs, err := h.webhookUsecase.List(r.Context(), r.URL.Query().Get("status"))
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListHub failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list subscriptions.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"subscriptions": subs})
}

// GetHub godoc
// GET /v1/hub/{id}
func (h *HTTPHandler) GetHub(w http.ResponseWriter, r *http.Request) {
	if !h.webhooksReady(w, r) {
		return
	}
	sub, err := h.webhookUsecase.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		h.logger.ErrorContext(r.Context(), "GetHub failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to retrieve subscription.")
		return
	}
	if sub == nil {
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "Subscription not found.")
		return
	}
	respond(w, http.StatusOK, sub)
}

// RotateHubSecret godoc
// POST /v1/hub/{id}/rotate-secret
func (h *HTTPHandler) RotateHubSecret(w http.ResponseWriter, r *http.Request) {
	if !h.webhooksReady(w, r) {
		return
	}
	// The body is optional: absent, or an empty token, means generate one.
	var req struct {
		VerifyToken string `json:"verify_token"`
		Secret      string `json:"secret"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	reg, err := h.webhookUsecase.RotateSecret(r.Context(), r.PathValue("id"),
		firstNonEmpty(req.VerifyToken, req.Secret))
	if err != nil {
		h.writeWebhookError(w, r, "RotateHubSecret", err)
		return
	}
	respond(w, http.StatusOK, map[string]any{
		"subscription_id":   reg.Subscription.SubscriptionID,
		"signing_secret":    reg.Secret,
		"secret_rotated_at": reg.Subscription.SecretRotatedAt,
		"note":              "The previous secret stops working immediately.",
	})
}

// SetHubStatus godoc
// PATCH /v1/hub/{id}
func (h *HTTPHandler) SetHubStatus(w http.ResponseWriter, r *http.Request) {
	if !h.webhooksReady(w, r) {
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}
	sub, err := h.webhookUsecase.SetStatus(r.Context(), r.PathValue("id"), req.Status)
	if err != nil {
		h.writeWebhookError(w, r, "SetHubStatus", err)
		return
	}
	respond(w, http.StatusOK, sub)
}

// DeleteHub godoc
// DELETE /v1/hub/{id}
func (h *HTTPHandler) DeleteHub(w http.ResponseWriter, r *http.Request) {
	if !h.webhooksReady(w, r) {
		return
	}
	if err := h.webhookUsecase.Delete(r.Context(), r.PathValue("id")); err != nil {
		h.writeWebhookError(w, r, "DeleteHub", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ListDeliveries godoc
// GET /v1/webhooks/deliveries?subscription_id=&status=&limit=
//
// The delivery log. This is what makes "did you send it, and what did they say"
// answerable — the question support gets every time a tenant says a webhook
// never arrived.
func (h *HTTPHandler) ListDeliveries(w http.ResponseWriter, r *http.Request) {
	if !h.webhooksReady(w, r) {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	deliveries, err := h.webhookUsecase.ListDeliveries(r.Context(),
		r.URL.Query().Get("subscription_id"), r.URL.Query().Get("status"), limit)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListDeliveries failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list deliveries.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"deliveries": deliveries})
}

// PublishEvent godoc
// POST /v1/events/publish
//
// Fan-out entry point for other ZoikoNex domains: billing calls this when an
// invoice is issued, payments when a capture settles. Scope-gated, because being
// able to publish an arbitrary event into a tenant's webhook stream is a
// platform-level capability, not something a tenant does to itself.
func (h *HTTPHandler) PublishEvent(w http.ResponseWriter, r *http.Request) {
	if !h.webhooksReady(w, r) {
		return
	}
	// The body IS the canonical v3.0 envelope and is forwarded to tenants byte
	// for byte. This handler does not unmarshal it into a local struct, because
	// doing so would silently drop any field this service does not know about —
	// exactly the fork ED-2026-08 DEF-02 was raised for.
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxInvokeBody))
	if err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Could not read request body.")
		return
	}
	if !json.Valid(raw) {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
		return
	}

	result, err := h.fanoutUsecase.Publish(r.Context(), raw, GetTenantID(r.Context()), isPlatformCaller(r))
	if err != nil {
		switch {
		case errors.Is(err, webhookUC.ErrEventIncomplete), errors.Is(err, webhookUC.ErrEventNotObject):
			respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
		case strings.Contains(err.Error(), "another tenant"):
			respondHTTPError(w, r, http.StatusForbidden, "FORBIDDEN", err.Error())
		default:
			h.logger.ErrorContext(r.Context(), "PublishEvent failed", slog.String("error", err.Error()))
			respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to queue event for delivery.")
		}
		return
	}
	respond(w, http.StatusAccepted, result)
}

// ListDeliveryAttempts godoc
// GET /v1/webhooks/deliveries/{id}/attempts
//
// The ED-2026-08 §7.2 attempt history for one delivery: outcome class, breaker
// state, latency and a bounded response fingerprint per attempt. This is the
// record that answers "what exactly did we send, when, and what came back"
// without keeping response bodies.
func (h *HTTPHandler) ListDeliveryAttempts(w http.ResponseWriter, r *http.Request) {
	if !h.webhooksReady(w, r) {
		return
	}
	deliveryID := r.PathValue("id")
	if deliveryID == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Delivery ID is required.")
		return
	}
	attempts, err := h.attemptRepo.ListByDelivery(r.Context(), deliveryID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "ListDeliveryAttempts failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list delivery attempts.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"attempts": attempts})
}

func (h *HTTPHandler) writeWebhookError(w http.ResponseWriter, r *http.Request, op string, err error) {
	switch {
	case errors.Is(err, webhookUC.ErrSubscriptionNotFound):
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "Subscription not found.")
	case errors.Is(err, webhookUC.ErrInvalidStatus):
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	default:
		// Callback validation failures are the caller's fault, so they are a 400
		// rather than the generic 422 — the message names the exact rule broken.
		h.logger.WarnContext(r.Context(), op+" rejected", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	}
}

func isPlatformCaller(r *http.Request) bool {
	return isTrustedPlatformAdmin(GetClaims(r.Context()))
}

// isSuperAdmin reports a caller who may override the separate-person rule of
// connector activation: the platform roles, plus super_admin. Like every
// platform authority it needs identity-tenancy's platform_tenant assertion as
// well (see isTrustedPlatformAdmin): a role name alone is one a tenant could
// hold, since identity reserves these names only outside the platform tenant.
func isSuperAdmin(r *http.Request) bool {
	claims := GetClaims(r.Context())
	if claims == nil || !claims.PlatformTenant {
		return false
	}
	for _, role := range claims.Roles {
		if role == "role_platform_admin" || role == "Platform Owner" || role == "super_admin" {
			return true
		}
	}
	return false
}

// parseTMFQuery reads a TMF688 hub query string into an event-type filter.
// TMF clients send eventType=a,b; anything else is ignored rather than rejected,
// which keeps a conformant client working without us implementing the full
// TMF filter grammar.
func parseTMFQuery(q string) []string {
	const key = "eventType="
	for _, clause := range splitAny(q, "&;") {
		if len(clause) > len(key) && clause[:len(key)] == key {
			return splitAny(clause[len(key):], ",")
		}
	}
	return nil
}

func splitAny(s, seps string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if containsRune(seps, r) {
			if cur != "" {
				out = append(out, cur)
			}
			cur = ""
			continue
		}
		cur += string(r)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

func containsRune(s string, r rune) bool {
	for _, c := range s {
		if c == r {
			return true
		}
	}
	return false
}

// firstNonEmpty returns the first non-blank value, so a field accepted under two
// spellings does not need the same check written twice at each call site.
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
