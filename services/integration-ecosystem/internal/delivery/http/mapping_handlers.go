package http

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	dommap "zoikonex/integration-ecosystem/internal/domain/mapping"
	domonb "zoikonex/integration-ecosystem/internal/domain/onboarding"
)

// The INT-ARC-012 mapping registry surface.
//
// integration_mapping_versions has existed since migration 000010 with no writer
// at all — one SELECT and nothing else. So a mapping could be declared to exist
// and could never be given contents, which meant every translation in the service
// was either absent or embedded in code: the thing is_registered was added to
// forbid.

// CreateMappingDefinition godoc
// POST /v1/connectors/{id}/mappings
//
// Creates a mapping version, always unregistered. There is no parameter to create
// one registered: registration is an attestation by a second identity
// (INT-MON-006), and a mapping that arrived pre-registered would be an
// attestation nobody made.
func (h *HTTPHandler) CreateMappingDefinition(w http.ResponseWriter, r *http.Request) {
	if h.mappings == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED", "the mapping registry is not configured")
		return
	}
	connectorID := r.PathValue("id")
	if connectorID == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "connector ID is required")
		return
	}

	var req struct {
		Name     string `json:"mapping_name"`
		Version  string `json:"version"`
		SpecURL  string `json:"mapping_spec_url"`
		SpecHash string `json:"mapping_spec_hash"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "invalid request body")
		return
	}
	if req.Name == "" || req.Version == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT",
			"mapping_name and version are required: an unversioned mapping cannot be reasoned about later")
		return
	}

	created, err := h.mappings.CreateDefinition(r.Context(), dommap.Definition{
		ConnectorID: connectorID,
		Name:        req.Name,
		Version:     req.Version,
		SpecURL:     req.SpecURL,
		SpecHash:    req.SpecHash,
		CreatedBy:   ActorFromContext(r.Context()),
	})
	if err != nil {
		h.writeMappingError(w, r, "CreateMappingDefinition", err)
		return
	}
	respond(w, http.StatusCreated, created)
}

// AddMappingEntries godoc
// POST /v1/mappings/{id}/entries
//
// Adds translation pairs. Both directions must stay unambiguous: a provider value
// already mapped from a different canonical value is refused, because reading it
// back could not then say which canonical value it means.
func (h *HTTPHandler) AddMappingEntries(w http.ResponseWriter, r *http.Request) {
	if h.mappings == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED", "the mapping registry is not configured")
		return
	}
	mappingID := r.PathValue("id")

	var req struct {
		Entries []struct {
			Kind           string `json:"entry_kind"`
			CanonicalValue string `json:"canonical_value"`
			ProviderValue  string `json:"provider_value"`
			Notes          string `json:"notes"`
		} `json:"entries"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "invalid request body")
		return
	}
	if len(req.Entries) == 0 {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "at least one entry is required")
		return
	}

	entries := make([]dommap.Entry, 0, len(req.Entries))
	for _, e := range req.Entries {
		entries = append(entries, dommap.Entry{
			Kind:           dommap.Kind(e.Kind),
			CanonicalValue: e.CanonicalValue,
			ProviderValue:  e.ProviderValue,
			Notes:          e.Notes,
		})
	}

	created, err := h.mappings.AddEntries(r.Context(), mappingID, ActorFromContext(r.Context()), entries)
	if err != nil {
		h.writeMappingError(w, r, "AddMappingEntries", err)
		return
	}
	respond(w, http.StatusCreated, map[string]any{"entries": created})
}

// RegisterMapping godoc
// POST /v1/mappings/{id}/register
//
// Attests a mapping is fit for production. INT-ARC-012: an unregistered mapping
// does not resolve, so this is what makes it usable.
//
// It refuses a self-registration. A plan mapping decides what a subscriber is
// billed for, which makes it a financial mapping under INT-MON-006, and the
// author does not get to attest their own work.
func (h *HTTPHandler) RegisterMapping(w http.ResponseWriter, r *http.Request) {
	if h.mappings == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED", "the mapping registry is not configured")
		return
	}

	// Optional body {"override_reason": "..."}: a super-admin registering a
	// mapping they wrote. Anyone else giving a reason is refused, not ignored.
	var body struct {
		OverrideReason string `json:"override_reason"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Request body is not valid JSON.")
			return
		}
	}
	reason := strings.TrimSpace(body.OverrideReason)
	if reason != "" {
		if !isSuperAdmin(r) {
			respondHTTPError(w, r, http.StatusForbidden, "OVERRIDE_NOT_PERMITTED",
				"Only a super-admin can register a mapping they wrote.")
			return
		}
		if n := utf8.RuneCountInString(reason); n < domonb.MinOverrideReason || n > domonb.MaxOverrideReason {
			respondHTTPError(w, r, http.StatusUnprocessableEntity, "VALIDATION_ERROR",
				"An override reason needs 10 to 500 characters.")
			return
		}
		h.logger.WarnContext(r.Context(), "super-admin registered their own mapping",
			slog.String("actor", ActorFromContext(r.Context())), slog.String("mapping_id", r.PathValue("id")))
	}
	registered, err := h.mappings.Register(r.Context(), r.PathValue("id"), ActorFromContext(r.Context()), reason)
	if err != nil {
		h.writeMappingError(w, r, "RegisterMapping", err)
		return
	}
	respond(w, http.StatusOK, map[string]any{
		"status":  "REGISTERED",
		"mapping": registered,
		"note":    "this mapping now resolves; entries may still be added, but an existing pair is changed by deactivating it and adding a new one",
	})
}

// ListMappingDefinitions godoc
// GET /v1/connectors/{id}/mappings
func (h *HTTPHandler) ListMappingDefinitions(w http.ResponseWriter, r *http.Request) {
	if h.mappings == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED", "the mapping registry is not configured")
		return
	}
	definitions, err := h.mappings.ListDefinitions(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeMappingError(w, r, "ListMappingDefinitions", err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"mappings": definitions})
}

// ListMappingEntries godoc
// GET /v1/mappings/{id}/entries?entry_kind=
func (h *HTTPHandler) ListMappingEntries(w http.ResponseWriter, r *http.Request) {
	if h.mappings == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED", "the mapping registry is not configured")
		return
	}
	entries, err := h.mappings.ListEntries(r.Context(), r.PathValue("id"),
		dommap.Kind(r.URL.Query().Get("entry_kind")))
	if err != nil {
		h.writeMappingError(w, r, "ListMappingEntries", err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"entries": entries})
}

// DeactivateMappingEntry godoc
// DELETE /v1/mapping-entries/{id}
//
// Retires an entry without deleting it. A mapping that was once in force is what
// explains a historical translation — why an invoice from March says what it says
// (INT-MAP-006).
func (h *HTTPHandler) DeactivateMappingEntry(w http.ResponseWriter, r *http.Request) {
	if h.mappings == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "MISCONFIGURED", "the mapping registry is not configured")
		return
	}
	if err := h.mappings.Deactivate(r.Context(), r.PathValue("id"), ActorFromContext(r.Context())); err != nil {
		h.writeMappingError(w, r, "DeactivateMappingEntry", err)
		return
	}
	respond(w, http.StatusOK, map[string]string{"status": "DEACTIVATED"})
}

func (h *HTTPHandler) writeMappingError(w http.ResponseWriter, r *http.Request, op string, err error) {
	switch {
	case errors.Is(err, dommap.ErrSelfRegistration):
		respondHTTPError(w, r, http.StatusConflict, "SELF_REGISTRATION", err.Error())
	case errors.Is(err, dommap.ErrAlreadyRegistered):
		respondHTTPError(w, r, http.StatusConflict, "ALREADY_REGISTERED", err.Error())
	case errors.Is(err, dommap.ErrEmptyMapping):
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "EMPTY_MAPPING", err.Error())
	case errors.Is(err, dommap.ErrAmbiguous):
		respondHTTPError(w, r, http.StatusConflict, "MAPPING_AMBIGUOUS", err.Error())
	case errors.Is(err, dommap.ErrNoMapping):
		respondHTTPError(w, r, http.StatusNotFound, "MAPPING_NOT_FOUND", err.Error())
	case errors.Is(err, dommap.ErrConnectorNotFound):
		// Same answer for another tenant's connector and a missing one.
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", "Connector not found.")
	case errors.Is(err, dommap.ErrVersionExists):
		respondHTTPError(w, r, http.StatusConflict, "MAPPING_VERSION_EXISTS", err.Error())
	case errors.Is(err, dommap.ErrInvalidKind), errors.Is(err, dommap.ErrIncomplete):
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, dommap.ErrBlockedInternalSKU):
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "BLOCKED_INTERNAL_SKU", err.Error())
	default:
		h.logger.ErrorContext(r.Context(), op+" failed", slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR",
			"the mapping registry could not complete the request")
	}
}
