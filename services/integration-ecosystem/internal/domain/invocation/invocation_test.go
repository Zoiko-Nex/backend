package invocation

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// The alert query finds login failures with LoginFailedPattern, so a summary
// produced with LoginFailedFormat must match it. LIKE's % is translated to .*
// here; the pattern has no _ or escapes.
func TestLoginFailedPatternMatchesFormat(t *testing.T) {
	summary := fmt.Errorf(LoginFailedFormat, "nexus", errors.New("401 Unauthorized")).Error()
	re := regexp.MustCompile("^" + strings.ReplaceAll(regexp.QuoteMeta(LoginFailedPattern), "%", ".*") + "$")
	if !re.MatchString(summary) {
		t.Fatalf("%q does not match LIKE %q", summary, LoginFailedPattern)
	}
	if re.MatchString("provider returned 401: login to portal failed") {
		t.Fatal("pattern matches a provider error that only mentions a login")
	}
}
