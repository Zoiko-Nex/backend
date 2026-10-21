package http

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"zoikonex/integration-ecosystem/internal/domain/resultcode"
	resultcodeUC "zoikonex/integration-ecosystem/internal/usecase/resultcode"
)

// recordingCodes validates like the real repository and keeps what it was given.
type recordingCodes struct{ imported []resultcode.Entry }

func (r *recordingCodes) List(context.Context, string) ([]resultcode.Entry, error) {
	return r.imported, nil
}
func (r *recordingCodes) Import(_ context.Context, req resultcodeUC.ImportRequest) (resultcode.ImportResult, error) {
	if err := resultcode.ValidateBatch(req.Entries); err != nil {
		return resultcode.ImportResult{}, err
	}
	r.imported = req.Entries
	return resultcode.ImportResult{Created: len(req.Entries)}, nil
}

func importRequest(t *testing.T, h *HTTPHandler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/connectors/c1/result-codes/import", strings.NewReader(body))
	req.SetPathValue("id", "c1")
	rec := httptest.NewRecorder()
	h.ImportResultCodes(rec, req)
	return rec
}

func TestImportResultCodesAppliesDocumentProvenance(t *testing.T) {
	codes := &recordingCodes{}
	h := &HTTPHandler{resultCodes: codes, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}

	rec := importRequest(t, h, `{
		"source_document": "MVNOC GENS error table",
		"source_version": "2026-10-21",
		"result_codes": [
			{"code":"GENS-0013","code_family":"CARRIER","severity":"ERROR","outcome_class":"BUSINESS_REJECTION","message":"Invalid MSISDN"}
		]}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if got := codes.imported[0]; got.SourceDocument != "MVNOC GENS error table" || got.SourceVersion != "2026-10-21" {
		t.Fatalf("document provenance not applied to the row: %+v", got)
	}
}

func TestImportResultCodesNamesTheBadRow(t *testing.T) {
	h := &HTTPHandler{resultCodes: &recordingCodes{}, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}

	rec := importRequest(t, h, `{
		"source_document": "MVNOC GENS error table",
		"result_codes": [
			{"code":"GENS-0013","code_family":"CARRIER","severity":"ERROR","outcome_class":"BUSINESS_REJECTION","message":"Invalid MSISDN"},
			{"code":"GENS-0268","code_family":"CARRIER","severity":"WARNING","outcome_class":"BUSINESS_REJECTION","message":"Default brand set"}
		]}`)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status %d, want 422: %s", rec.Code, rec.Body)
	}
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	msg, _ := body["message"].(string)
	if !strings.Contains(msg, "row 1") || !strings.Contains(msg, "GENS-0268") {
		t.Fatalf("the error should name the failing row, got %q", msg)
	}
}

func TestResultCodeRoutesFailClosedWithoutRegistry(t *testing.T) {
	h := &HTTPHandler{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if rec := importRequest(t, h, `{}`); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", rec.Code)
	}
}
