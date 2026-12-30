// Package notification remembers which staff notifications a person has read.
// The notifications themselves are the open tasks of each domain, which the
// console reads there. Only their keys are kept here, never their content.
package notification

import (
	"context"
	"errors"
	"regexp"
	"time"
)

const (
	// MaxKeys is how many can be marked in one call.
	MaxKeys = 200
	// Keep is how long a mark is held. A task still open after it is new again.
	Keep = 180 * 24 * time.Hour
)

var ErrKeys = errors.New("keys must hold 1 to 200 notification keys, such as ticket:<id>:late")

// A key is a kind, an id and an optional state. No free text, so nothing about
// a customer can end up here.
var key = regexp.MustCompile(`^[a-z][a-z-]{1,30}:[A-Za-z0-9-]{1,64}(:[a-z0-9-]{1,30})?$`)

func Check(keys []string) error {
	if len(keys) == 0 || len(keys) > MaxKeys {
		return ErrKeys
	}
	for _, k := range keys {
		if !key.MatchString(k) {
			return ErrKeys
		}
	}
	return nil
}

type Repository interface {
	// Read lists the keys a person marked since a moment.
	Read(ctx context.Context, tenantID, userID string, since time.Time) ([]string, error)
	// Mark records keys as read now and forgets the person's marks from before a moment.
	Mark(ctx context.Context, tenantID, userID string, keys []string, now, forget time.Time) error
}
