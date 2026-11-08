package sbom

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestBuildIsDeterministicAndComplete(t *testing.T) {
	modules := []Module{
		{Path: "github.com/anorebel/anorebelcoin", Version: "(devel)", Main: true},
		{Path: "github.com/foo/bar", Version: "v1.2.3", Sum: "h1:x"},
		{Path: "github.com/aaa/first", Version: "v0.1.0"},
	}
	created := time.Unix(0, 0).UTC()
	first := render(t, Build(modules, "arne-0.1.0", created))
	second := render(t, Build([]Module{modules[2], modules[0], modules[1]}, "arne-0.1.0", created))
	if first != second {
		t.Fatal("module order changed the document")
	}

	var doc Document
	if err := json.Unmarshal([]byte(first), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.SPDXVersion != SPDX || doc.Name != "arne-0.1.0" {
		t.Fatalf("document = %+v", doc)
	}
	if len(doc.Packages) != len(modules) || len(doc.DocumentDescribes) != len(modules) {
		t.Fatalf("packages = %d, describes = %d", len(doc.Packages), len(doc.DocumentDescribes))
	}
	if doc.Packages[0].Name != "github.com/aaa/first" {
		t.Fatalf("packages not sorted: %+v", doc.Packages)
	}
	if !strings.HasSuffix(doc.Packages[1].ExternalRefs[0].ReferenceLocator, "@0.0.0") {
		t.Fatalf("devel version = %q", doc.Packages[1].ExternalRefs[0].ReferenceLocator)
	}
	seen := map[string]bool{}
	for _, pkg := range doc.Packages {
		if seen[pkg.SPDXID] {
			t.Fatalf("duplicate ID %q", pkg.SPDXID)
		}
		seen[pkg.SPDXID] = true
	}
}

func render(t *testing.T, doc Document) string {
	t.Helper()
	var buf bytes.Buffer
	if err := Write(&buf, doc); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}
