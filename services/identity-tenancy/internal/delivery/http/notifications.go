package http

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	dom "zoikonex/identity-tenancy/internal/domain/notification"
)

// SetNotifications turns on remembering which notifications a person has read.
func (h *HTTPHandler) SetNotifications(repo dom.Repository) { h.notifications = repo }

// notificationReader is the signed-in person, or nil after the refusal is written.
func (h *HTTPHandler) notificationReader(w http.ResponseWriter, r *http.Request) *JWTClaims {
	c := GetClaims(r.Context())
	if c == nil || c.IdentityType != "Human" || !isUUID(c.Sub) || !isUUID(c.TenantID) {
		h.respondError(w, http.StatusForbidden, "PERSON_REQUIRED", "Only a signed-in person has notifications.")
		return nil
	}
	return c
}

// GetNotificationReads answers GET /v1/me/notification-reads.
func (h *HTTPHandler) GetNotificationReads(w http.ResponseWriter, r *http.Request) {
	me := h.notificationReader(w, r)
	if me == nil {
		return
	}
	keys, err := h.notifications.Read(r.Context(), me.TenantID, me.Sub, time.Now().Add(-dom.Keep))
	if err != nil {
		h.logger.Error("notification reads", slog.String("user_id", me.Sub), slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not read your notifications.")
		return
	}
	if keys == nil {
		keys = []string{}
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

// MarkNotificationsRead answers POST /v1/me/notification-reads.
func (h *HTTPHandler) MarkNotificationsRead(w http.ResponseWriter, r *http.Request) {
	me := h.notificationReader(w, r)
	if me == nil {
		return
	}
	var req struct {
		Keys []string `json:"keys"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<15)).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}
	if err := dom.Check(req.Keys); err != nil {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return
	}
	now := time.Now().UTC()
	if err := h.notifications.Mark(r.Context(), me.TenantID, me.Sub, req.Keys, now, now.Add(-dom.Keep)); err != nil {
		h.logger.Error("notification reads", slog.String("user_id", me.Sub), slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not mark the notifications as read.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
