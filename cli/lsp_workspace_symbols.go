package cli

import (
	"crypto/sha256"
	"io/fs"
	"log/slog"
	"net/url"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nexssp/kernel/xfs"
)

func (s *flowLanguageServer) handleWorkspaceSymbol(message lspMessage) error {
	var params struct {
		Query string `json:"query"`
	}
	valid, err := s.decodeParams(message, &params)
	if err != nil || !valid {
		return err
	}
	return s.respond(message.ID, s.workspaceSymbols(params.Query))
}

func (s *flowLanguageServer) workspaceSymbols(query string) []map[string]any {
	documentSymbols := s.workspaceSymbolDocuments()
	query = strings.ToLower(query)
	type workspaceSymbol struct {
		name       string
		kind       any
		uri        string
		rangeValue lspRange
	}
	symbols := make([]workspaceSymbol, 0)
	uris := make([]string, 0, len(documentSymbols))
	for uri := range documentSymbols {
		uris = append(uris, uri)
	}
	sort.Strings(uris)
	for _, uri := range uris {
		for _, symbol := range documentSymbols[uri] {
			name, _ := symbol["name"].(string)
			if !strings.Contains(strings.ToLower(name), query) {
				continue
			}
			selectionRange, ok := symbol["selectionRange"].(lspRange)
			if !ok {
				continue
			}
			symbols = append(symbols, workspaceSymbol{
				name:       name,
				kind:       symbol["kind"],
				uri:        uri,
				rangeValue: selectionRange,
			})
		}
	}
	sort.SliceStable(symbols, func(i, j int) bool {
		if symbols[i].name != symbols[j].name {
			return symbols[i].name < symbols[j].name
		}
		return symbols[i].uri < symbols[j].uri
	})
	results := make([]map[string]any, 0, len(symbols))
	for _, symbol := range symbols {
		results = append(results, map[string]any{
			"name": symbol.name,
			"kind": symbol.kind,
			"location": map[string]any{
				"uri":       symbol.uri,
				lspRangeKey: symbol.rangeValue,
			},
		})
	}
	return results
}

type lspWorkspaceSymbolFile struct {
	digest  [sha256.Size]byte
	symbols []map[string]any
}

func (s *flowLanguageServer) workspaceSymbolDocuments() map[string][]map[string]any {
	documents := make(map[string][]map[string]any, len(s.documents))
	openByPath := make(map[string]struct{}, len(s.documents))
	openURIs := make([]string, 0, len(s.documents))
	for uri := range s.documents {
		openURIs = append(openURIs, uri)
	}
	sort.Strings(openURIs)
	for _, uri := range openURIs {
		source := s.documents[uri]
		entry := s.schemaCacheEntry(uri, source)
		documents[uri] = lspDocumentSymbolsFromIndex(source, entry.sourceIndex)
		if path := lspFileURIPath(uri); path != "" {
			openByPath[lspSchemaPathKey(path)] = struct{}{}
		}
	}
	if s.rootPath != "" {
		s.addWorkspaceSymbolFiles(s.rootPath, documents, openByPath)
	}
	return documents
}

//nolint:gocyclo // Walks the workspace while applying the same filters as other LSP discovery.
func (s *flowLanguageServer) addWorkspaceSymbolFiles(configuredRoot string, documents map[string][]map[string]any, openByPath map[string]struct{}) {
	rootPath, err := filepath.Abs(configuredRoot)
	if err != nil {
		slog.Debug("workspace symbol root is unavailable", "path", configuredRoot, "error", err)
		return
	}
	root, err := xfs.OpenRoot(rootPath)
	if err != nil {
		slog.Debug("workspace symbol root is unavailable", "path", rootPath, "error", err)
		return
	}
	defer func() {
		if err := root.Close(); err != nil {
			slog.Debug("workspace symbol root close failed", "path", rootPath, "error", err)
		}
	}()

	rootFS := root.FS()
	if s.workspaceSymbolCache == nil {
		s.workspaceSymbolCache = make(map[string]lspWorkspaceSymbolFile)
	}
	seen := make(map[string]struct{}, len(s.workspaceSymbolCache))
	walkErr := fs.WalkDir(rootFS, ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			slog.Debug("workspace symbol path is unavailable", "path", path, "error", walkErr)
			return nil
		}
		if entry.IsDir() {
			if path != "." {
				name := entry.Name()
				_, excluded := lintDiscoveryExcludedDirs[name]
				if excluded || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
					return fs.SkipDir
				}
			}
			return nil
		}
		name := entry.Name()
		if !entry.Type().IsRegular() || !strings.HasSuffix(name, ".nflow") || strings.HasPrefix(name, "_") {
			return nil
		}
		filePath := filepath.Join(rootPath, filepath.FromSlash(path))
		if _, open := openByPath[lspSchemaPathKey(filePath)]; open {
			return nil
		}
		content, readErr := fs.ReadFile(rootFS, path)
		if readErr != nil {
			slog.Debug("workspace symbol source is unavailable", "path", filePath, "error", readErr)
			return nil
		}
		uri := (&url.URL{Scheme: "file", Path: filepath.ToSlash(filePath)}).String()
		digest := sha256.Sum256(content)
		cached, cachedOK := s.workspaceSymbolCache[uri]
		if cachedOK && cached.digest == digest {
			documents[uri] = cached.symbols
			seen[uri] = struct{}{}
			return nil
		}
		source := string(content)
		index, _, _, _, err := s.sourceIndexAndMetadata(uri, source)
		if err != nil {
			slog.Debug("workspace symbol source index is partial", "uri", uri, "error", err)
		}
		symbols := lspDocumentSymbolsFromIndex(source, index)
		documents[uri] = symbols
		s.workspaceSymbolCache[uri] = lspWorkspaceSymbolFile{
			digest: digest, symbols: symbols,
		}
		seen[uri] = struct{}{}
		return nil
	})
	if walkErr != nil {
		slog.Debug("workspace symbol scan stopped", "path", rootPath, "error", walkErr)
	}
	for uri := range s.workspaceSymbolCache {
		if _, exists := seen[uri]; !exists {
			delete(s.workspaceSymbolCache, uri)
		}
	}
}
