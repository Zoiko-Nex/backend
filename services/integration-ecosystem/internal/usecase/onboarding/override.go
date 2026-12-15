package onboarding

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	dom "zoikonex/integration-ecosystem/internal/domain/onboarding"
)

// ErrOverrideReason refuses a super-admin override without a usable reason.
var ErrOverrideReason = errors.New("a super-admin override needs a reason of 10 to 500 characters")

type soloOverrideKey struct{}

// WithSoloOverride marks ctx as a super-admin acting alone, for the reason
// given. Only the HTTP layer sets it, and only for a caller holding a
// super-admin role; see dom.MinOverrideReason for what it lifts.
func WithSoloOverride(ctx context.Context, reason string) (context.Context, error) {
	reason = strings.TrimSpace(reason)
	if n := utf8.RuneCountInString(reason); n < dom.MinOverrideReason || n > dom.MaxOverrideReason {
		return ctx, ErrOverrideReason
	}
	return context.WithValue(ctx, soloOverrideKey{}, reason), nil
}

// soloOverride is the override reason on ctx, or "" when none was given.
func soloOverride(ctx context.Context) string {
	s, _ := ctx.Value(soloOverrideKey{}).(string)
	return s
}
