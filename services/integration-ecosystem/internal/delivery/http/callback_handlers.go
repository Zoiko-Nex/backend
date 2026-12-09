package http

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	domcb "zoikonex/integration-ecosystem/internal/domain/callback"
	callbackUC "zoikonex/integration-ecosystem/internal/usecase/callback"
)

// Provider callbacks (ZN-INT-IDD-001 §7, Appendix A).

// providerCallbackPrefix is the public path MVNOC posts to. The router's
// bypass of the JWT chain and the route registration share it.
const providerCallbackPrefix = "/v1/callbacks/nexus/"

// maxCallbackBody bounds what is read from an unauthenticated caller.
const maxCallbackBody = 1 << 20

// loggablePath is a request path safe to log. A provider callback URL carries
// its endpoint's secret as the last segment, and a logged URL is a usable one.
func loggablePath(path string) string {
	rest, ok := strings.CutPrefix(path, providerCallbackPrefix)
	if !ok {
		return path
	}
	endpointID, _, _ := strings.Cut(rest, "/")
	return providerCallbackPrefix + endpointID + "/***"
}

// CallbackConfig is deployment configuration for the public route.
type CallbackConfig struct {
	// PublicBaseURL composes the full URL handed to the provider, e.g.
	// https://api.zoikonex.com. Empty: only the path is returned.
	PublicBaseURL string
	// TrustedProxies are our own load balancers. X-Forwarded-For is honoured
	// only from them; otherwise any caller could claim an allowlisted address.
	TrustedProxies []netip.Prefix
}

// sourceAddr is the caller's address: the TCP peer, unless the peer is one of
// our proxies, in which case the right-most X-Forwarded-For entry that is not
// itself a trusted proxy.
func (c CallbackConfig) sourceAddr(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	trusted := func(a netip.Addr) bool {
		for _, p := range c.TrustedProxies {
			if p.Contains(a.Unmap()) {
				return true
			}
		}
		return false
	}
	if !trusted(peer) {
		return peer.Unmap()
	}
	// Every X-Forwarded-For line, in order: a proxy may add its own line rather
	// than append, and reading only the first would trust the caller's.
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return netip.Addr{}
		}
		if !trusted(a) {
			return a.Unmap()
		}
	}
	return peer.Unmap()
}

// ReceiveProviderCallback godoc
// POST /v1/callbacks/nexus/{endpoint_id}/{token}
//
// Public: the provider has no ZoikoNex identity. The URL secret and the source
// allowlist authenticate it; the endpoint establishes the tenant.
func (h *HTTPHandler) ReceiveProviderCallback(w http.ResponseWriter, r *http.Request) {
	if h.callbacks == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED", "provider callbacks are not configured")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxCallbackBody+1))
	if err != nil || len(body) > maxCallbackBody {
		respondHTTPError(w, r, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "callback body too large")
		return
	}
	reply := h.callbacks.Receive(r.Context(), callbackUC.Inbound{
		EndpointID: r.PathValue("endpoint_id"),
		Token:      r.PathValue("token"),
		Source:     h.callbackConfig.sourceAddr(r),
		Body:       body,
	})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(reply.Status)
	_, _ = w.Write(reply.Body)
}

// endpointResponse is an endpoint on the wire. No tenant, no token hash
// (ZN-ADR-018).
type endpointResponse struct {
	CallbackEndpointID     string    `json:"callback_endpoint_id"`
	AllowedSourceCIDRs     []string  `json:"allowed_source_cidrs"`
	EnforceSourceAllowlist bool      `json:"enforce_source_allowlist"`
	PortOutUnavailableCode string    `json:"port_out_unavailable_code"`
	RedeliveryWindowSecs   int       `json:"redelivery_window_seconds"`
	URLPath                string    `json:"url_path_template"`
	CreatedAt              time.Time `json:"created_at"`
	CreatedBy              string    `json:"created_by"`
	UpdatedAt              time.Time `json:"updated_at"`
}

func toEndpointResponse(ep *domcb.Endpoint) endpointResponse {
	return endpointResponse{
		CallbackEndpointID: ep.CallbackEndpointID, AllowedSourceCIDRs: ep.AllowedSourceCIDRs,
		EnforceSourceAllowlist: ep.EnforceSourceAllowlist, PortOutUnavailableCode: ep.PortOutUnavailableCode,
		RedeliveryWindowSecs: int(ep.RedeliveryWindow / time.Second),
		URLPath:              providerCallbackPrefix + ep.CallbackEndpointID + "/{token}",
		CreatedAt:            ep.CreatedAt, CreatedBy: ep.CreatedBy, UpdatedAt: ep.UpdatedAt,
	}
}

// endpointSettingsRequest changes an endpoint. An absent field keeps its
// value (on create: the safe default); an empty allowed_source_cidrs list is a
// deliberate "accept from nowhere".
type endpointSettingsRequest struct {
	AllowedSourceCIDRs      *[]string `json:"allowed_source_cidrs"`
	EnforceSourceAllowlist  *bool     `json:"enforce_source_allowlist"`
	PortOutUnavailableCode  *string   `json:"port_out_unavailable_code"`
	RedeliveryWindowSeconds *int      `json:"redelivery_window_seconds"`
	// Rotate must be set to replace an active endpoint (create only).
	Rotate bool `json:"rotate"`
}

func (req endpointSettingsRequest) patch() domcb.SettingsPatch {
	p := domcb.SettingsPatch{AllowedSourceCIDRs: req.AllowedSourceCIDRs, EnforceSourceAllowlist: req.EnforceSourceAllowlist}
	if req.PortOutUnavailableCode != nil && strings.TrimSpace(*req.PortOutUnavailableCode) != "" {
		p.PortOutUnavailableCode = req.PortOutUnavailableCode
	}
	if req.RedeliveryWindowSeconds != nil {
		w := time.Duration(*req.RedeliveryWindowSeconds) * time.Second
		p.RedeliveryWindow = &w
	}
	return p
}

func (h *HTTPHandler) callbacksReady(w http.ResponseWriter, r *http.Request) bool {
	if h.callbacks == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED", "provider callbacks are not configured")
		return false
	}
	for _, name := range []string{"id", "endpoint_id"} {
		if v := r.PathValue(name); v != "" && !isValidUUID(v) {
			respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", name+" must be a UUID")
			return false
		}
	}
	return true
}

func (h *HTTPHandler) writeCallbackError(w http.ResponseWriter, r *http.Request, op string, err error) {
	switch {
	case errors.Is(err, domcb.ErrEndpointNotFound):
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "no active callback endpoint for this connector")
	case errors.Is(err, domcb.ErrEndpointExists):
		respondHTTPError(w, r, http.StatusConflict, "CALLBACK_ENDPOINT_EXISTS", err.Error())
	case errors.Is(err, domcb.ErrInvalidCIDR), errors.Is(err, domcb.ErrNeverApprove),
		errors.Is(err, domcb.ErrUnknownPortOutCode), errors.Is(err, domcb.ErrRedeliveryWindow):
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", err.Error())
	default:
		h.logger.ErrorContext(r.Context(), op+" failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "could not update the callback endpoint")
	}
}

// CreateCallbackEndpoint godoc
// POST /v1/connectors/{id}/callback-endpoints
//
// Creates the connector's callback endpoint. With "rotate": true it replaces
// the active one, keeping any setting the body omits; without it an active
// endpoint is a 409, so a retried request cannot retire the URL the provider
// holds. The response carries the URL — secret included — exactly once.
func (h *HTTPHandler) CreateCallbackEndpoint(w http.ResponseWriter, r *http.Request) {
	if !h.callbacksReady(w, r) {
		return
	}
	var req endpointSettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "invalid request body")
		return
	}
	created, err := h.callbacks.CreateEndpoint(r.Context(), r.PathValue("id"), ActorFromContext(r.Context()), req.patch(), req.Rotate)
	if err != nil {
		h.writeCallbackError(w, r, "CreateCallbackEndpoint", err)
		return
	}
	path := providerCallbackPrefix + created.Endpoint.CallbackEndpointID + "/" + created.Token
	out := map[string]any{
		"endpoint": toEndpointResponse(created.Endpoint),
		"url_path": path,
		"note":     "the URL contains a secret and is shown only now; rotating the endpoint retires it",
	}
	if base := strings.TrimRight(h.callbackConfig.PublicBaseURL, "/"); base != "" {
		out["url"] = base + path
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, http.StatusCreated, out)
}

// GetCallbackEndpoint godoc
// GET /v1/connectors/{id}/callback-endpoints
func (h *HTTPHandler) GetCallbackEndpoint(w http.ResponseWriter, r *http.Request) {
	if !h.callbacksReady(w, r) {
		return
	}
	ep, err := h.callbacks.ActiveEndpoint(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeCallbackError(w, r, "GetCallbackEndpoint", err)
		return
	}
	respond(w, http.StatusOK, toEndpointResponse(ep))
}

// UpdateCallbackEndpoint godoc
// PUT /v1/connectors/{id}/callback-endpoints/{endpoint_id}
func (h *HTTPHandler) UpdateCallbackEndpoint(w http.ResponseWriter, r *http.Request) {
	if !h.callbacksReady(w, r) {
		return
	}
	var req endpointSettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "invalid request body")
		return
	}
	ep, err := h.callbacks.UpdateEndpoint(r.Context(), r.PathValue("id"), r.PathValue("endpoint_id"),
		ActorFromContext(r.Context()), req.patch())
	if err != nil {
		h.writeCallbackError(w, r, "UpdateCallbackEndpoint", err)
		return
	}
	respond(w, http.StatusOK, toEndpointResponse(ep))
}

// ListProviderCallbacks godoc
// GET /v1/connectors/{id}/callbacks?limit=
func (h *HTTPHandler) ListProviderCallbacks(w http.ResponseWriter, r *http.Request) {
	if !h.callbacksReady(w, r) {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	rows, err := h.callbacks.ListReceived(r.Context(), r.PathValue("id"), limit)
	if err != nil {
		h.writeCallbackError(w, r, "ListProviderCallbacks", err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"callbacks": rows})
}

// ListCallbackRefusals godoc
// GET /v1/connectors/{id}/callback-refusals
//
// Source addresses that presented the endpoint's secret and were refused by
// its allowlist, with counts and first/last seen. Not an allowlist to copy: an
// address is added only once the provider confirms it.
func (h *HTTPHandler) ListCallbackRefusals(w http.ResponseWriter, r *http.Request) {
	if !h.callbacksReady(w, r) {
		return
	}
	rows, err := h.callbacks.ListRefusals(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeCallbackError(w, r, "ListCallbackRefusals", err)
		return
	}
	if rows == nil {
		rows = []domcb.Refusal{}
	}
	respond(w, http.StatusOK, map[string]any{"refusals": rows})
}
