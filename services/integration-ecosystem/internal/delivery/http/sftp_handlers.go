package http

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"zoikonex/integration-ecosystem/internal/adapter/sftpfile"
	sftpfilesUC "zoikonex/integration-ecosystem/internal/usecase/sftpfiles"
)

// SetSFTPFiles attaches the SFTP file reader.
func (h *HTTPHandler) SetSFTPFiles(uc *sftpfilesUC.Usecase) { h.sftpFiles = uc }

// ListSFTPFiles godoc
// GET /v1/connectors/{id}/sftp/files?path=  (scope integration:mft:read)
//
// Lists a folder on the connector's SFTP server. Read-only.
func (h *HTTPHandler) ListSFTPFiles(w http.ResponseWriter, r *http.Request) {
	if h.sftpFiles == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "SFTP_UNAVAILABLE", "SFTP file reading needs the credential store; it is not configured.")
		return
	}
	dir := r.URL.Query().Get("path")
	entries, err := h.sftpFiles.ListFiles(r.Context(), r.PathValue("id"), dir)
	if err != nil {
		h.sftpError(w, r, "ListSFTPFiles", err)
		return
	}
	if dir == "" {
		dir = "."
	}
	respond(w, http.StatusOK, map[string]any{"path": dir, "entries": entries})
}

// PreviewSFTPFile godoc
// GET /v1/connectors/{id}/sftp/preview?path=&rows=  (scope integration:mft:read)
//
// Describes one file without keeping it: size, SHA-256, line count,
// delimiter, header and up to 20 sample rows. Identifiers, PINs, PUKs and eSIM
// activation codes are masked.
func (h *HTTPHandler) PreviewSFTPFile(w http.ResponseWriter, r *http.Request) {
	if h.sftpFiles == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "SFTP_UNAVAILABLE", "SFTP file reading needs the credential store; it is not configured.")
		return
	}
	file := r.URL.Query().Get("path")
	if file == "" {
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", "path is required.")
		return
	}
	rows, err := strconv.Atoi(r.URL.Query().Get("rows"))
	if err != nil {
		rows = 5
	}
	p, err := h.sftpFiles.PreviewFile(r.Context(), r.PathValue("id"), file, rows)
	if err != nil {
		h.sftpError(w, r, "PreviewSFTPFile", err)
		return
	}
	respond(w, http.StatusOK, p)
}

// SFTPSIMBatch godoc
// GET /v1/connectors/{id}/sftp/sim-batch?path=  (scope integration:mft:sim-export)
//
// Reads one MVNO-C SIM file and answers the batch to stage in
// order-management (POST /v1/sim-inventory/batches). Full ICCIDs are in the
// answer, so it has its own scope and is never cached. PINs, PUKs and
// activation codes are not returned.
func (h *HTTPHandler) SFTPSIMBatch(w http.ResponseWriter, r *http.Request) {
	if h.sftpFiles == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "SFTP_UNAVAILABLE", "SFTP file reading needs the credential store; it is not configured.")
		return
	}
	e, err := h.sftpFiles.SIMBatch(r.Context(), r.PathValue("id"), r.URL.Query().Get("path"))
	if err != nil {
		h.sftpError(w, r, "SFTPSIMBatch", err)
		return
	}
	h.logger.InfoContext(r.Context(), "SIM file read for staging", slog.String("connector_id", r.PathValue("id")),
		slog.String("file_sha256", e.Batch.SourceFileSHA256), slog.Int("rows", e.Rows), slog.Int("on_carrier_line", e.OnCarrierLine))
	w.Header().Set("Cache-Control", "no-store")
	respond(w, http.StatusOK, e)
}

// SFTPLines godoc
// GET /v1/connectors/{id}/sftp/lines  (scope integration:mft:line-export)
//
// Answers the account's lines on MVNO-C's newest daily report, to adopt
// existing lines (#193). Full numbers and ICCIDs are in the answer, so it has
// its own scope and is never cached. IMSIs are not returned.
func (h *HTTPHandler) SFTPLines(w http.ResponseWriter, r *http.Request) {
	if h.sftpFiles == nil {
		respondHTTPError(w, r, http.StatusServiceUnavailable, "SFTP_UNAVAILABLE", "SFTP file reading needs the credential store; it is not configured.")
		return
	}
	e, err := h.sftpFiles.Lines(r.Context(), r.PathValue("id"))
	if err != nil {
		h.sftpError(w, r, "SFTPLines", err)
		return
	}
	h.logger.InfoContext(r.Context(), "carrier line report exported", slog.String("connector_id", r.PathValue("id")),
		slog.String("file_sha256", e.LineReport.SHA256), slog.Int("lines", e.LineReport.Lines))
	w.Header().Set("Cache-Control", "no-store")
	respond(w, http.StatusOK, e)
}

func (h *HTTPHandler) sftpError(w http.ResponseWriter, r *http.Request, op string, err error) {
	switch {
	case errors.Is(err, sftpfilesUC.ErrNotFound):
		respondHTTPError(w, r, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, sftpfilesUC.ErrNotSFTP), errors.Is(err, sftpfile.ErrBadAddress), errors.Is(err, sftpfile.ErrNotAFile), errors.Is(err, sftpfilesUC.ErrNotSIMFile):
		respondHTTPError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, sftpfilesUC.ErrNotUsable):
		respondHTTPError(w, r, http.StatusConflict, "CONNECTOR_NOT_USABLE", err.Error())
	case errors.Is(err, sftpfilesUC.ErrNoCredential), errors.Is(err, sftpfilesUC.ErrNotPinned), errors.Is(err, sftpfile.ErrNoPinnedKey):
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "NOT_CONFIGURED", err.Error())
	case errors.Is(err, sftpfilesUC.ErrUnknownLayout), errors.Is(err, sftpfilesUC.ErrNoLineReport), errors.Is(err, sftpfile.ErrTooLarge):
		respondHTTPError(w, r, http.StatusUnprocessableEntity, "FILE_NOT_USABLE", err.Error())
	case errors.Is(err, sftpfilesUC.ErrStoreUnavailable):
		// The cause names the Vault path: logged, not returned.
		h.logger.ErrorContext(r.Context(), op+": credential store unavailable", slog.String("connector_id", r.PathValue("id")), slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusServiceUnavailable, "CREDENTIAL_STORE_UNAVAILABLE", "The credential store cannot be read, so the SFTP login could not be loaded. The stored login is not affected; do not submit it again. Try later.")
	case errors.Is(err, sftpfile.ErrHostKeyMismatch):
		h.logger.ErrorContext(r.Context(), op+": SFTP host key mismatch", slog.String("connector_id", r.PathValue("id")))
		respondHTTPError(w, r, http.StatusBadGateway, "HOST_KEY_MISMATCH", err.Error())
	default:
		// Login refused, timeout, missing path: the server's answer, without
		// the login.
		h.logger.WarnContext(r.Context(), op+" failed", slog.String("connector_id", r.PathValue("id")), slog.String("error", err.Error()))
		respondHTTPError(w, r, http.StatusBadGateway, "SFTP_FAILED", err.Error())
	}
}
