// Package sbom renders the Go module graph as an SPDX 2.3 document.
//
// The output is deterministic for a given module set, name, and time, so it can
// be regenerated and compared as part of a release check.
package sbom

import (
	"encoding/json"
	"io"
	"sort"
	"strings"
	"time"
)

// SPDX is the document version this package emits.
const SPDX = "SPDX-2.3"

// Module is one entry from `go list -m -json all`.
type Module struct {
	Path    string  `json:"Path"`
	Version string  `json:"Version"`
	Sum     string  `json:"Sum"`
	Main    bool    `json:"Main"`
	Replace *Module `json:"Replace"`
}

// Document is an SPDX 2.3 JSON document.
type Document struct {
	SPDXID            string       `json:"SPDXID"`
	SPDXVersion       string       `json:"spdxVersion"`
	CreationInfo      CreationInfo `json:"creationInfo"`
	Name              string       `json:"name"`
	DataLicense       string       `json:"dataLicense"`
	DocumentNamespace string       `json:"documentNamespace"`
	DocumentDescribes []string     `json:"documentDescribes"`
	Packages          []Package    `json:"packages"`
}

// CreationInfo records the tool and creation time.
type CreationInfo struct {
	Created  string   `json:"created"`
	Creators []string `json:"creators"`
}

// Package is one Go module.
type Package struct {
	SPDXID           string        `json:"SPDXID"`
	Name             string        `json:"name"`
	VersionInfo      string        `json:"versionInfo"`
	DownloadLocation string        `json:"downloadLocation"`
	FilesAnalyzed    bool          `json:"filesAnalyzed"`
	LicenseConcluded string        `json:"licenseConcluded"`
	LicenseDeclared  string        `json:"licenseDeclared"`
	CopyrightText    string        `json:"copyrightText"`
	ExternalRefs     []ExternalRef `json:"externalRefs,omitempty"`
}

// ExternalRef is an SPDX package external reference.
type ExternalRef struct {
	ReferenceCategory string `json:"referenceCategory"`
	ReferenceType     string `json:"referenceType"`
	ReferenceLocator  string `json:"referenceLocator"`
}

// Build renders modules as an SPDX document named name.
func Build(modules []Module, name string, created time.Time) Document {
	sorted := append([]Module(nil), modules...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })

	doc := Document{
		SPDXID:            "SPDXRef-DOCUMENT",
		SPDXVersion:       SPDX,
		Name:              name,
		DataLicense:       "CC0-1.0",
		DocumentNamespace: "https://coin.anorebel.net/spdx/" + name,
		CreationInfo: CreationInfo{
			Created:  created.UTC().Format(time.RFC3339),
			Creators: []string{"Tool: arne-sbom"},
		},
	}
	for _, module := range sorted {
		if module.Path == "" {
			continue
		}
		version := module.Version
		if version == "" || version == "(devel)" {
			version = "0.0.0"
		}
		id := "SPDXRef-Package-" + identifier(module.Path)
		doc.Packages = append(doc.Packages, Package{
			SPDXID:           id,
			Name:             module.Path,
			VersionInfo:      version,
			DownloadLocation: "NOASSERTION",
			FilesAnalyzed:    false,
			LicenseConcluded: "NOASSERTION",
			LicenseDeclared:  "NOASSERTION",
			CopyrightText:    "NOASSERTION",
			ExternalRefs: []ExternalRef{{
				ReferenceCategory: "PACKAGE-MANAGER",
				ReferenceType:     "purl",
				ReferenceLocator:  "pkg:golang/" + module.Path + "@" + version,
			}},
		})
		doc.DocumentDescribes = append(doc.DocumentDescribes, id)
	}
	return doc
}

// Write encodes the document as indented JSON.
func Write(w io.Writer, doc Document) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(doc)
}

func identifier(path string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-':
			return r
		default:
			return '-'
		}
	}, path)
}
