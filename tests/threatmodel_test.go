package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestThreatModelCoversEveryComponent fails when a new top-level internal
// package is added without a threat-model row. New components therefore force
// a documentation review in the same change.
func TestThreatModelCoversEveryComponent(t *testing.T) {
	doc, err := os.ReadFile("../docs/security.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(doc)
	if !strings.Contains(text, "## Release review") {
		t.Fatal("threat model has no release review section")
	}

	entries, err := os.ReadDir("../internal")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		sources, err := filepath.Glob(filepath.Join("../internal", entry.Name(), "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		sources = withoutTests(sources)
		if len(sources) == 0 {
			continue
		}
		if !strings.Contains(text, "internal/"+entry.Name()) {
			t.Errorf("internal/%s has no threat-model row", entry.Name())
		}
	}
}

func withoutTests(paths []string) []string {
	kept := paths[:0]
	for _, path := range paths {
		if !strings.HasSuffix(path, "_test.go") {
			kept = append(kept, path)
		}
	}
	return kept
}
