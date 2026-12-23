package main

// Guards against docs that fall behind the code: every setting and table must
// be documented, and every link between the docs must resolve.

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// backendSource returns the non-test Go source of the backend.
func backendSource(t *testing.T) string {
	t.Helper()
	var src strings.Builder
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		data, err := os.ReadFile(path)
		src.Write(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return src.String()
}

func TestDeploymentGuideListsEverySetting(t *testing.T) {
	doc := readRepoFile(t, "docs/deployment.md")
	// Names passed to a reader such as os.Getenv, and the RATE_LIMIT_* table.
	re := regexp.MustCompile(`[eE]nv\w*\("([A-Z][A-Z0-9_]*)"|\{"(RATE_LIMIT_\w+)"`)
	found := re.FindAllStringSubmatch(backendSource(t), -1)
	if len(found) < 30 {
		t.Fatalf("found only %d settings in the source: the pattern is broken", len(found))
	}
	for _, m := range found {
		name := m[1] + m[2]
		if !strings.Contains(doc, "| `"+name+"` |") {
			t.Errorf("docs/deployment.md settings table missing %s", name)
		}
	}
}

func TestDevelopmentDocsListEveryTable(t *testing.T) {
	doc := readRepoFile(t, "docs/development.md")
	re := regexp.MustCompile(`CREATE TABLE IF NOT EXISTS (\w+)`)
	found := re.FindAllStringSubmatch(backendSource(t), -1)
	if len(found) < 30 {
		t.Fatalf("found only %d tables in the source: the pattern is broken", len(found))
	}
	for _, m := range found {
		if !strings.Contains(doc, "| `"+m[1]+"` |") {
			t.Errorf("docs/development.md schema table missing %s", m[1])
		}
	}
}

// advisoryForm is a GitHub page of the repo, not a file in it.
const advisoryForm = "../../security/advisories/new"

var (
	codeFence  = regexp.MustCompile("(?ms)^ *```.*?^ *```")
	heading    = regexp.MustCompile(`(?m)^#+ +(.+)$`)
	slugDrop   = regexp.MustCompile(`[^\p{L}\p{N}_ -]`)
	relMDLink  = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	isExternal = regexp.MustCompile(`^[a-z]+:`)
)

// anchors returns the heading ids GitHub gives a markdown document.
func anchors(doc string) map[string]bool {
	ids := map[string]bool{}
	for _, m := range heading.FindAllStringSubmatch(codeFence.ReplaceAllString(doc, ""), -1) {
		slug := slugDrop.ReplaceAllString(strings.ToLower(strings.TrimSpace(m[1])), "")
		ids[strings.ReplaceAll(slug, " ", "-")] = true
	}
	return ids
}

func TestDocLinksResolve(t *testing.T) {
	files := []string{"README.md", "AGENTS.md", "CONTRIBUTING.md", "SECURITY.md", "deploy/README.md", "frontend/README.md"}
	guides, err := filepath.Glob("../docs/*.md")
	if err != nil || len(guides) == 0 {
		t.Fatalf("no guides found: %v", err)
	}
	for _, g := range guides {
		files = append(files, "docs/"+filepath.Base(g))
	}
	for _, f := range files {
		doc := codeFence.ReplaceAllString(readRepoFile(t, f), "")
		for _, m := range relMDLink.FindAllStringSubmatch(doc, -1) {
			if isExternal.MatchString(m[1]) || m[1] == advisoryForm {
				continue
			}
			path, anchor, _ := strings.Cut(m[1], "#")
			target := f
			if path != "" {
				target = filepath.Join(filepath.Dir(f), path)
			}
			if _, err := os.Stat(filepath.Join("..", target)); err != nil {
				t.Errorf("%s links to %s, which does not exist", f, m[1])
				continue
			}
			if anchor != "" && !anchors(readRepoFile(t, target))[anchor] {
				t.Errorf("%s links to %s: no such heading", f, m[1])
			}
		}
	}
}
