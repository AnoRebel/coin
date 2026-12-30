package tests

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// mdLink matches inline Markdown links and images: [text](target) and
// ![alt](target).
var mdLink = regexp.MustCompile(`\]\(([^)\s]+)\)`)

// TestDocumentationLinksResolve fails on a broken relative link or anchor so a
// moved section cannot rot silently.
var swallowsPage = regexp.MustCompile(`(?m)^\s*<([A-Z][A-Za-z]*\s*/?>|[a-z]+-[a-z-]+\s*/>)`)

func TestDocumentationLinksResolve(t *testing.T) {
	files, err := filepath.Glob("../docs/*.md")
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, "../README.md")

	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		// The site's parser takes everything after such a tag as its content.
		if tag := swallowsPage.FindString(text); tag != "" {
			t.Errorf("%s: %q hides the rest of the page on the docs site; use a lowercase tag and close it", file, strings.TrimSpace(tag))
		}
		for _, match := range mdLink.FindAllStringSubmatch(text, -1) {
			target := match[1]
			if isExternal(target) {
				continue
			}
			// The site publishes only docs/, so a link out of it breaks there.
			if strings.HasPrefix(target, "../") {
				t.Errorf("%s: %q is not on the docs site; link to it on GitHub", file, target)
			}
			checkLink(t, file, target)
		}
	}
}

func isExternal(target string) bool {
	return strings.HasPrefix(target, "http://") ||
		strings.HasPrefix(target, "https://") ||
		strings.HasPrefix(target, "mailto:")
}

func checkLink(t *testing.T, from, target string) {
	t.Helper()
	path, anchor := target, ""
	if i := strings.Index(target, "#"); i >= 0 {
		path, anchor = target[:i], target[i+1:]
	}
	resolved := from
	if path != "" {
		resolved = filepath.Join(filepath.Dir(from), path)
	}
	raw, err := os.ReadFile(resolved)
	if err != nil {
		t.Errorf("%s: broken link %q: %v", from, target, err)
		return
	}
	if anchor == "" || (path != "" && !strings.HasSuffix(path, ".md")) {
		return
	}
	if decoded, err := url.PathUnescape(anchor); err == nil {
		anchor = strings.ToLower(decoded)
	}
	for _, slug := range headingSlugs(string(raw)) {
		if slug == anchor {
			return
		}
	}
	t.Errorf("%s: link %q has no matching heading", from, target)
}

func headingSlugs(text string) []string {
	var slugs []string
	inFence := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence || !strings.HasPrefix(line, "#") {
			continue
		}
		body := strings.TrimSpace(strings.TrimLeft(line, "#"))
		if body == "" {
			continue
		}
		slugs = append(slugs, slugify(body))
	}
	return slugs
}

// slugify follows GitHub's heading anchor rules: lowercase, drop punctuation,
// and turn spaces into hyphens.
func slugify(heading string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(heading) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteRune('-')
		}
	}
	return b.String()
}

// TestDocsCatalogueMatchesFiles keeps the front page catalogue and docs/ in
// sync. A new guide without a catalogue entry, or a stale entry after a rename,
// fails here.
func TestDocsCatalogueMatchesFiles(t *testing.T) {
	catalogue, err := os.ReadFile("../apps/docs/app/app.config.ts")
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, match := range regexp.MustCompile(`slug:\s*"([a-z0-9-]+)"`).FindAllStringSubmatch(string(catalogue), -1) {
		listed[match[1]] = true
	}
	if len(listed) == 0 {
		t.Fatal("no catalogue entries found")
	}

	files, err := filepath.Glob("../docs/*.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		slug := strings.TrimSuffix(filepath.Base(file), ".md")
		if slug == "README" {
			continue
		}
		if !listed[slug] {
			t.Errorf("docs/%s.md has no catalogue entry in apps/docs/app/app.config.ts", slug)
		}
		delete(listed, slug)
	}
	for slug := range listed {
		if _, err := os.Stat("../docs/" + slug + ".md"); err != nil {
			t.Errorf("catalogue entry %q has no docs/%s.md", slug, slug)
		}
	}
}
