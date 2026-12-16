package postgres

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every event type the service emits must have a canonical name: the outbox
// refuses an unknown one and rolls the change back, so a missing line here makes
// the feature fail every time. Use case tests run on an in-memory outbox and
// cannot see it; commercial details shipped broken that way.
func TestEveryEmittedEventHasACanonicalName(t *testing.T) {
	emitted := regexp.MustCompile(`(?:emit\(ctx, |EventType:\s+|transition\([^,"]+, |return )"([A-Z][A-Za-z]+)"`)
	found := 0
	for _, root := range []string{"../../usecase", "../../domain"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, m := range emitted.FindAllStringSubmatch(string(src), -1) {
				// A bare return is only an event when it names a connector change.
				if strings.HasPrefix(m[0], "return ") && !strings.HasPrefix(m[1], "Connector") {
					continue
				}
				found++
				if _, ok := mapEventName(m[1]); !ok {
					t.Errorf("%s emits %q, which has no entry in eventNames", path, m[1])
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if found < 20 {
		t.Fatalf("only %d emitted events found; the pattern no longer matches the code", found)
	}
}
