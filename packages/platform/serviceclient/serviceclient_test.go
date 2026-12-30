package serviceclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDoReadsAFileWholeOrNotAtAll(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"t","expires_in":600}`))
			return
		}
		_, _ = w.Write([]byte("%PDF-"))
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, TokenURL: srv.URL + "/token", ClientID: "c", ClientSecret: "s"}, nil)
	f := File{Max: 5}
	if err := c.Do(context.Background(), http.MethodGet, "t", "/f", nil, &f); err != nil || string(f.Body) != "%PDF-" {
		t.Fatalf("%q, %v", f.Body, err)
	}
	if err := c.Do(context.Background(), http.MethodGet, "t", "/f", nil, &File{Max: 4}); err == nil {
		t.Fatal("a file over the limit was taken")
	}
}
