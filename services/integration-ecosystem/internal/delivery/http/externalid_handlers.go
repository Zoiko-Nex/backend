package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"zoikonex/integration-ecosystem/internal/domain/externalid"
)

// RegisterExternalIdentifier godoc
// POST /v1/external-identifiers
//
// §9. A provider's identifier is a reference, not a ZoikoNex primary key, and
// this is where the two are bound.
//
// Re-registering an identical mapping succeeds: a partner feed replaying is
// normal traffic. Registering the same external id against a *different*
// canonical resource is INT-MAP-004 — a hard conflict, answered 409 and never
// resolved by overwriting.
func (h *HTTPHandler) RegisterExternalIdentifier(w http.ResponseWriter, r *http.Request) {
	if h.externalIDRepo == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED",
			"the external identifier registry is not configured")
		return
	}

	var req struct {
		PartnerID             string `json:"partner_id"`
		ExternalResourceType  string `json:"external_resource_type"`
		ExternalID            string `json:"external_id"`
		CanonicalResourceType string `json:"canonical_resource_type"`
		CanonicalID           string `json:"canonical_id"`
		ConnectionID          string `json:"connection_id"`
		InterfaceID           string `json:"interface_id"`
		SourceReference       string `json:"source_reference"`
		MappingVersion        string `json:"mapping_version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "invalid request body")
		return
	}

	mapping := externalid.Mapping{
		PartnerID:             req.PartnerID,
		ExternalResourceType:  req.ExternalResourceType,
		ExternalID:            req.ExternalID,
		CanonicalResourceType: req.CanonicalResourceType,
		CanonicalID:           req.CanonicalID,
		ConnectionID:          req.ConnectionID,
		InterfaceID:           req.InterfaceID,
		SourceReference:       req.SourceReference,
		MappingVersion:        req.MappingVersion,
		CorrelationID:         GetCorrelationID(r.Context()),
	}
	if err := mapping.Validate(); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "MAPPING_INCOMPLETE", err.Error())
		return
	}

	created, err := h.externalIDRepo.Register(r.Context(), mapping)
	if err != nil {
		h.writeExternalIDError(w, r, "RegisterExternalIdentifier", err)
		return
	}
	respond(w, http.StatusCreated, created)
}

// ResolveExternalIdentifier godoc
// GET /v1/external-identifiers/resolve
//
// Both directions of §9, chosen by which parameters are supplied:
//
//	?partner_id=&external_resource_type=&external_id=   what their id means here
//	?canonical_resource_type=&canonical_id=             what they call our resource
//
// The second returns a list. Several partners may each hold a reference to the
// same order, which is not a conflict; INT-MAP-001 constrains only the other
// direction, where one external id resolves to exactly one canonical resource.
func (h *HTTPHandler) ResolveExternalIdentifier(w http.ResponseWriter, r *http.Request) {
	if h.externalIDRepo == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED",
			"the external identifier registry is not configured")
		return
	}
	q := r.URL.Query()

	if externalID := q.Get("external_id"); externalID != "" {
		partnerID := q.Get("partner_id")
		resourceType := q.Get("external_resource_type")
		if partnerID == "" || resourceType == "" {
			respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT",
				"partner_id and external_resource_type are required alongside external_id")
			return
		}
		mapping, err := h.externalIDRepo.ResolveExternal(r.Context(), partnerID, resourceType, externalID)
		if err != nil {
			h.writeExternalIDError(w, r, "ResolveExternalIdentifier", err)
			return
		}
		respond(w, http.StatusOK, mapping)
		return
	}

	if canonicalID := q.Get("canonical_id"); canonicalID != "" {
		resourceType := q.Get("canonical_resource_type")
		if resourceType == "" {
			respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT",
				"canonical_resource_type is required alongside canonical_id")
			return
		}
		mappings, err := h.externalIDRepo.ResolveCanonical(r.Context(), resourceType, canonicalID)
		if err != nil {
			h.writeExternalIDError(w, r, "ResolveExternalIdentifier", err)
			return
		}
		respond(w, http.StatusOK, map[string]any{"mappings": mappings})
		return
	}

	respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT",
		"supply either external_id (with partner_id and external_resource_type) or canonical_id (with canonical_resource_type)")
}

// ListExternalIdentifiers godoc
// GET /v1/external-identifiers?partner_id=&limit=
//
// Tombstoned mappings are included: the registry is also the record of what a
// partner used to hold.
func (h *HTTPHandler) ListExternalIdentifiers(w http.ResponseWriter, r *http.Request) {
	if h.externalIDRepo == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED",
			"the external identifier registry is not configured")
		return
	}

	partnerID := r.URL.Query().Get("partner_id")
	if partnerID == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "partner_id is required")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))

	mappings, err := h.externalIDRepo.ListForPartner(r.Context(), partnerID, limit)
	if err != nil {
		h.writeExternalIDError(w, r, "ListExternalIdentifiers", err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"mappings": mappings})
}

// TombstoneExternalIdentifier godoc
// POST /v1/external-identifiers/{id}/tombstone
//
// INT-LCM-007 on partner decommissioning. Not a delete — INT-LCM-008 keeps the
// evidence of what the mapping once pointed at, and the external id becomes
// available again because the active partner scope it belonged to is over.
func (h *HTTPHandler) TombstoneExternalIdentifier(w http.ResponseWriter, r *http.Request) {
	if h.externalIDRepo == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED",
			"the external identifier registry is not configured")
		return
	}

	id := r.PathValue("id")
	if id == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "mapping ID is required")
		return
	}

	var req struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.Reason == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT",
			"a reason is required: a tombstone with no explanation is what this is meant to avoid")
		return
	}

	mapping, err := h.externalIDRepo.Tombstone(r.Context(), id, req.Reason)
	if err != nil {
		h.writeExternalIDError(w, r, "TombstoneExternalIdentifier", err)
		return
	}
	respond(w, http.StatusOK, mapping)
}

func (h *HTTPHandler) writeExternalIDError(w http.ResponseWriter, r *http.Request, op string, err error) {
	switch {
	case errors.Is(err, externalid.ErrConflict):
		respondHTTPError(w, r, http.StatusConflict, "EXTERNAL_ID_CONFLICT", err.Error())
	case errors.Is(err, externalid.ErrNotFound):
		respondHTTPError(w, r, http.StatusNotFound, "MAPPING_NOT_FOUND", err.Error())
	case errors.Is(err, externalid.ErrIncomplete), errors.Is(err, externalid.ErrNoLineage):
		respondHTTPError(w, r, http.StatusBadRequest, "MAPPING_INCOMPLETE", err.Error())
	default:
		h.logger.ErrorContext(r.Context(), op+" failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR",
			"the external identifier registry could not complete the request")
	}
}
