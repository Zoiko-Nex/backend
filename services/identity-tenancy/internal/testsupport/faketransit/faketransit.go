// Package faketransit is a test double for the calls the personal data vault
// makes to HashiCorp Vault's transit engine. It follows the documented API; it
// does not prove that a real Vault accepts them.
package faketransit

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const Token = "test-token"

type key struct {
	deletable bool
	wrapped   map[string]string // ciphertext -> plaintext
}

type Server struct {
	*httptest.Server
	mu     sync.Mutex
	keys   map[string]*key
	sealed bool
	calls  int
}

func New(t *testing.T) *Server {
	s := &Server{keys: map[string]*key{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

// Seal makes every call answer 503, as after a Vault restart.
func (s *Server) Seal(on bool) { s.mu.Lock(); s.sealed = on; s.mu.Unlock() }

// Keys returns how many subjects have a key. The tenants' search keys are not counted.
func (s *Server) Keys() (n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name := range s.keys {
		if !strings.HasPrefix(name, "pii-index-") {
			n++
		}
	}
	return n
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fail := func(code int) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(`{"errors":["refused"]}`))
	}
	if s.sealed {
		fail(503)
		return
	}
	if r.Header.Get("X-Vault-Token") != Token {
		fail(403)
		return
	}
	var in struct {
		Type            string `json:"type"`
		Plaintext       string `json:"plaintext"`
		Ciphertext      string `json:"ciphertext"`
		DeletionAllowed bool   `json:"deletion_allowed"`
		Batch           []struct {
			Input string `json:"input"`
		} `json:"batch_input"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	action, name, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v1/transit/"), "/")
	name, config := strings.CutSuffix(name, "/config")
	name = strings.TrimSuffix(name, "/sha2-256")
	k := s.keys[name]
	data := map[string]any{}
	switch {
	case action == "keys" && r.Method == http.MethodPost && !config:
		if k == nil {
			s.keys[name] = &key{wrapped: map[string]string{}}
		}
	case k == nil && r.Method == http.MethodGet:
		fail(404)
		return
	case k == nil:
		fail(400)
		return
	case action == "keys" && config:
		k.deletable = in.DeletionAllowed
	case action == "keys" && r.Method == http.MethodDelete:
		if !k.deletable {
			fail(400)
			return
		}
		delete(s.keys, name)
		w.WriteHeader(204)
		return
	case action == "keys":
	case action == "hmac":
		out := []map[string]string{}
		for _, b := range in.Batch {
			m := hmac.New(sha256.New, []byte(name)) // the name stands in for the secret key
			m.Write([]byte(b.Input))
			out = append(out, map[string]string{"hmac": "vault:v1:" + base64.StdEncoding.EncodeToString(m.Sum(nil))})
		}
		data["batch_results"] = out
	case action == "encrypt":
		s.calls++
		ct := "vault:v1:" + base64.StdEncoding.EncodeToString([]byte(name+string(rune('a'+s.calls))))
		k.wrapped[ct] = in.Plaintext
		data["ciphertext"] = ct
	case action == "decrypt":
		pt, ok := k.wrapped[in.Ciphertext]
		if !ok {
			fail(400)
			return
		}
		data["plaintext"] = pt
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}
