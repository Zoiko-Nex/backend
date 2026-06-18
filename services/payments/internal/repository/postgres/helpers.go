package postgres

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"
)

func marshalJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func unmarshalJSON(b []byte, v any) error {
	return json.Unmarshal(b, v)
}

// generateUUID returns a random v4 UUID string without external dependencies.
func generateUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func nullableText(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// nullableTime maps a zero time to SQL NULL.
func nullableTime(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return *t
}

type rowScanner interface {
	Scan(dest ...any) error
}
