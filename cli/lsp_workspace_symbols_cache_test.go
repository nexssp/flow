package cli

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestLanguageServerWorkspaceSymbolsReuseAndInvalidateFileCache(t *testing.T) {
	workspace := t.TempDir()
	path := filepath.Join(workspace, "symbols.nflow")
	source := "@schema OldSchema { Value int }\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	uri := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
	server := newFlowLanguageServer(t.Context(), nil)
	server.rootPath = workspace

	names := func(query string) map[string]bool {
		found := make(map[string]bool)
		for _, symbol := range server.workspaceSymbols(query) {
			name, _ := symbol["name"].(string)
			found[name] = true
		}
		return found
	}
	if !names("")["OldSchema"] {
		t.Fatal("initial workspace symbol scan did not find OldSchema")
	}
	entry, ok := server.workspaceSymbolCache[uri]
	if !ok {
		t.Fatal("disk workspace symbols were not cached")
	}
	entry.symbols = []map[string]any{{
		"name": "CacheHitOnly", "kind": 23, "selectionRange": lspRange{},
	}}
	server.workspaceSymbolCache[uri] = entry
	if !names("")["CacheHitOnly"] || names("")["OldSchema"] {
		t.Fatal("workspace symbol request did not reuse the cached symbol index")
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	updated := "@schema NewSchema { Value int }\n"
	if err := os.WriteFile(path, []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}
	// Preserve the exact size and timestamp to prove content hashing detects
	// same-size edits even when filesystem metadata does not change.
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	fresh := names("")
	if !fresh["NewSchema"] || fresh["CacheHitOnly"] {
		t.Fatalf("workspace symbol cache did not invalidate after file change: %#v", fresh)
	}
}
