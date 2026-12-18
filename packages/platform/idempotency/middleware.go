package idempotency

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
)

// TenantFromContext resolves the tenant id used to scope idempotency keys.
// Kept as a field so services that store the tenant differently can override it.
type TenantResolver func(*http.Request) string

func defaultTenant(r *http.Request) string {
	if t, ok := contextkeys.TenantID(r.Context()); ok {
		return t
	}
	return ""
}

// Middleware enforces server-side idempotency (CLAUDE.md P1-4) for mutating
// routes. It requires a client-supplied Idempotency-Key, fingerprints the
// request body, and:
//   - returns the cached response (with its original status) on a matching replay,
//   - returns 409 while a concurrent request with the same key is in flight,
//   - returns 422 when the same key is reused with a different payload,
//   - otherwise runs the handler and caches a successful (2xx) response.
//
// Non-2xx responses are not cached so a transient failure can be safely retried.
// A successful response that cannot be recorded keeps the key locked, so it is
// never run twice; see ErrOutcomeUnknown.
// writeErr writes the platform error envelope for the wrapping service.
func Middleware(store Store, tenant TenantResolver, writeErr func(w http.ResponseWriter, r *http.Request, status int, code, msg string)) func(http.Handler) http.Handler {
	if tenant == nil {
		tenant = defaultTenant
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := r.Header.Get("Idempotency-Key")
			if key == "" {
				writeErr(w, r, http.StatusBadRequest, "MISSING_IDEMPOTENCY_KEY",
					"Idempotency-Key header is required for this operation")
				return
			}

			// Buffer the body so we can fingerprint it and still pass it downstream.
			body, err := io.ReadAll(r.Body)
			if err != nil {
				writeErr(w, r, http.StatusBadRequest, "INVALID_INPUT", "could not read request body")
				return
			}
			_ = r.Body.Close()
			r.Body = io.NopCloser(bytes.NewReader(body))

			tenantID := tenant(r)
			fp := Fingerprint(r.Method, r.URL.Path, body)

			entry, found, err := store.GetOrLock(r.Context(), tenantID, key, fp)
			switch {
			case err == ErrFingerprintMismatch:
				writeErr(w, r, http.StatusUnprocessableEntity, "IDEMPOTENCY_KEY_REUSED",
					"Idempotency-Key was already used with a different request payload")
				return
			case err == ErrLockConflict:
				writeErr(w, r, http.StatusConflict, "IDEMPOTENCY_IN_PROGRESS",
					"a request with this Idempotency-Key is already being processed")
				return
			case errors.Is(err, ErrOutcomeUnknown):
				// Not run again: the interrupted request may have committed.
				writeErr(w, r, http.StatusConflict, "IDEMPOTENCY_OUTCOME_UNKNOWN",
					"the request with this Idempotency-Key was interrupted and its outcome is unknown; check the resource's state before retrying with a new key")
				return
			case err != nil:
				writeErr(w, r, http.StatusInternalServerError, "IDEMPOTENCY_ERROR", "idempotency store unavailable")
				return
			case found:
				status := entry.StatusCode
				if status == 0 {
					status = http.StatusOK
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Idempotent-Replay", "true")
				w.WriteHeader(status)
				_, _ = w.Write(entry.ResultJSON)
				return
			}

			// Lock acquired: run the handler while capturing the response.
			rec := &responseRecorder{ResponseWriter: w, buf: &bytes.Buffer{}, status: http.StatusOK}
			next.ServeHTTP(rec, r)

			// The handler has finished; recording its outcome must not depend on
			// the client still being connected, or a disconnect would strand the
			// key as LOCKED.
			recordCtx := context.WithoutCancel(r.Context())
			if rec.status >= 200 && rec.status < 300 {
				var raw json.RawMessage = rec.buf.Bytes()
				if len(raw) == 0 {
					raw = json.RawMessage("{}")
				}
				// If the response cannot be recorded the lock is kept, never
				// released: the handler succeeded, so releasing would let a retry
				// with this key run the write again. The key answers IN_PROGRESS,
				// then OUTCOME_UNKNOWN after StaleLockAfter, and the Sweeper
				// reports it.
				_ = store.Complete(recordCtx, tenantID, key, rec.status, raw)
			} else {
				// Do not cache failures — allow the client to retry the same key.
				_ = store.Release(recordCtx, tenantID, key)
			}
		})
	}
}

// responseRecorder tees the handler's response into a buffer so a successful
// response can be cached for idempotent replay while still streaming to the client.
type responseRecorder struct {
	http.ResponseWriter
	buf         *bytes.Buffer
	status      int
	wroteHeader bool
}

func (r *responseRecorder) WriteHeader(status int) {
	if !r.wroteHeader {
		r.status = status
		r.wroteHeader = true
		r.ResponseWriter.WriteHeader(status)
	}
}

func (r *responseRecorder) Write(b []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	r.buf.Write(b)
	return r.ResponseWriter.Write(b)
}
