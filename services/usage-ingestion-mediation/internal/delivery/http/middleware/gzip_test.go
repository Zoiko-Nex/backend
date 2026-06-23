package middleware

import (
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestGzipMiddleware_ConcurrentRecycling(t *testing.T) {
	// 1. Create a mock handler that returns a predictable payload
	handler := GzipMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "REPETITIVE_PAYLOAD_DATA_FOR_COMPRESSION_TEST_%s", r.URL.Query().Get("id"))
	}))

	const concurrency = 50
	var wg sync.WaitGroup
	wg.Add(concurrency)

	for i := 0; i < concurrency; i++ {
		go func(id int) {
			defer wg.Done()

			// 2. Mock a request with Accept-Encoding: gzip
			req := httptest.NewRequest("GET", fmt.Sprintf("/?id=%d", id), nil)
			req.Header.Set("Accept-Encoding", "gzip")
			rr := httptest.NewRecorder()

			handler.ServeHTTP(rr, req)

			// 3. Verify Response Headers
			if rr.Header().Get("Content-Encoding") != "gzip" {
				t.Errorf("Request %d: Expected Content-Encoding: gzip, got %s", id, rr.Header().Get("Content-Encoding"))
				return
			}

			// 4. Decompress and Verify Content Integrity
			reader, err := gzip.NewReader(rr.Body)
			if err != nil {
				t.Errorf("Request %d: Failed to create gzip reader: %v", id, err)
				return
			}
			defer reader.Close()

			decompressed, err := io.ReadAll(reader)
			if err != nil {
				t.Errorf("Request %d: Failed to decompress body: %v", id, err)
				return
			}

			expected := fmt.Sprintf("REPETITIVE_PAYLOAD_DATA_FOR_COMPRESSION_TEST_%d", id)
			if string(decompressed) != expected {
				t.Errorf("CORRUPTION DETECTED in Request %d: Expected '%s', got '%s'", id, expected, string(decompressed))
			}
		}(i)
	}

	wg.Wait()
}

func TestGzipMiddleware_MinSizeThreshold(t *testing.T) {
	// TODO: Assert that payloads < 860 bytes are NOT compressed
}
