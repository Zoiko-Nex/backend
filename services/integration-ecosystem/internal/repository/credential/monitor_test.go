package credential

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUnitStoreMonitor(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sys/health" {
			t.Errorf("asked %s", r.URL.Path)
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()
	var log bytes.Buffer
	m := NewStoreMonitor(srv.URL+"/", nil, slog.New(slog.NewTextHandler(&log, nil)))
	ctx := context.Background()

	step := func(code int, wantErr error, wantLog string) {
		t.Helper()
		status = code
		log.Reset()
		if err := m.Check(ctx); !errors.Is(err, wantErr) {
			t.Errorf("status %d: Check = %v, want %v", code, err, wantErr)
		}
		m.report(ctx)
		if wantLog == "" && log.Len() != 0 || !strings.Contains(log.String(), wantLog) {
			t.Errorf("status %d: log %q, want %q", code, log.String(), wantLog)
		}
		if wantErr != nil && !strings.Contains(log.String(), "severity=P1 alert="+StoreAlert) {
			t.Errorf("status %d was not raised as P1: %q", code, log.String())
		}
	}
	step(http.StatusOK, nil, "")
	step(http.StatusServiceUnavailable, ErrStoreUnavailable, "sealed")
	step(http.StatusServiceUnavailable, ErrStoreUnavailable, "sealed") // repeats until fixed
	step(http.StatusOK, nil, "available again")
	step(http.StatusOK, nil, "")
	step(http.StatusNotImplemented, ErrStoreUnavailable, "not initialised")

	srv.Close()
	if err := m.Check(ctx); !errors.Is(err, ErrStoreUnavailable) || strings.Contains(err.Error(), "127.0.0.1") {
		t.Errorf("unreachable store: Check = %v; the public health answer must not name the address", err)
	}
	if NewStoreMonitor("", nil, nil) != nil {
		t.Error("a deployment without Vault has nothing to monitor")
	}
}
