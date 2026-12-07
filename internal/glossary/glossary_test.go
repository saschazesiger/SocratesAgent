package glossary

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// A folder's words are what its documents name and how its files are
// called; ordinary words, values, section numbers and other people's code
// stay out.
func TestReadFindsTheProjectsWords(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module github.com/someone/Flarbnik\n\ngo 1.24\n",
		"README.md": "# Flarbnik\n\nBuilt on `Z-Dash` and OpenRouter, see WP3 and C.8. " +
			"The state is `done` or `running`; set `FLARB_HOME` and run `make check`.\n" +
			"```\nignoredInsideAFence\n```\n",
		"internal/chatview/chatview.js":      "",
		"internal/chatview/zorblaxRender.go": "",
		"vendor/other/elsewhereThing.go":     "",
		"node_modules/pkg/index.js":          "",
	}
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	terms := Read(dir)
	for _, want := range []string{"Flarbnik", "Z-Dash", "OpenRouter", "make check", "chatview", "zorblaxRender"} {
		if !slices.Contains(terms, want) {
			t.Errorf("%q is missing from %v", want, terms)
		}
	}
	for _, unwanted := range []string{"done", "running", "WP3", "C.8", "FLARB_HOME", "ignoredInsideAFence",
		"elsewhereThing", "index", "internal", "vendor"} {
		if slices.Contains(terms, unwanted) {
			t.Errorf("%q should not be in %v", unwanted, terms)
		}
	}
	if terms[0] != "Flarbnik" {
		t.Errorf("the project's own name should lead: %v", terms)
	}
	if Terms("") != nil || Read(filepath.Join(dir, "missing")) != nil {
		t.Error("a folder that is not there has words")
	}
}
