package transatel

import (
	"os"
	"strings"
	"testing"
)

// The README and RUNBOOK list every catalogue call with its path. If the
// catalogue changes and the docs do not, this fails, so the docs cannot drift
// into describing calls that no longer exist.
func TestDocsListTheCatalogue(t *testing.T) {
	for _, file := range []string{"README.md", "../../../RUNBOOK.md"} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		doc := string(b)
		for _, e := range Catalog() {
			if !strings.Contains(doc, "`"+e.Name+"`") || !strings.Contains(doc, e.Path) {
				t.Errorf("%s does not list %s at %s", file, e.Name, e.Path)
			}
		}
	}
}
