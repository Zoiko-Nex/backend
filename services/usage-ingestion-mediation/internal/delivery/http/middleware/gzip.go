package middleware

import (
	"compress/gzip"
	"net/http"
	"strings"
	"sync"
)

const (
	minCompressSize = 860 // Don't compress small payloads (metadata/errors)
)

type gzipResponseWriter struct {
	http.ResponseWriter
	writer *gzip.Writer
}

func (w *gzipResponseWriter) Write(b []byte) (int, error) {
	return w.writer.Write(b)
}

func (w *gzipResponseWriter) Header() http.Header {
	return w.ResponseWriter.Header()
}

func (w *gzipResponseWriter) WriteHeader(code int) {
	w.ResponseWriter.WriteHeader(code)
}

var gzipPool = sync.Pool{
	New: func() interface{} {
		gw, _ := gzip.NewWriterLevel(nil, gzip.BestSpeed) // Level 1-5 is best for high-traffic
		return gw
	},
}

// GzipMiddleware collapses the API payload at the network level.
// ARCHITECTURE RULE: High-velocity mediation records must be compressed
// to save bandwidth and reduce tail latency on mobile clients.
func GzipMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			next.ServeHTTP(w, r)
			return
		}

		// Set the Vary header so CDNs don't cache compressed content for non-gzip clients
		w.Header().Set("Vary", "Accept-Encoding")

		gw := gzipPool.Get().(*gzip.Writer)
		defer gzipPool.Put(gw)

		gzw := &gzipResponseWriter{
			ResponseWriter: w,
			writer:         gw,
		}
		gw.Reset(w)
		defer gw.Close()

		w.Header().Set("Content-Encoding", "gzip")
		// Content-Length must be deleted because it no longer matches the compressed body
		w.Header().Del("Content-Length")

		next.ServeHTTP(gzw, r)
	})
}
