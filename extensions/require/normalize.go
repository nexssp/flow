package require

import (
	"path"
	"path/filepath"
	"strings"
)

const adapterDirectory = "nexssflow"

const flowExtensionPrefix = "github.com/nexssp/flow/extensions/"

// NormalizeID extracts the canonical bundle ID from any target path.
// e.g. "github.com/nexssp/mybundle/nexssflow" -> "mybundle"
// e.g. "nflow-harness/loose/localtest_e152bdd9" -> "localtest"
func NormalizeID(target string) string {
	clean := strings.ReplaceAll(target, `\`, "/")
	clean = strings.TrimRight(clean, "/")
	if clean == "" {
		return ""
	}
	if strings.HasPrefix(clean, "nflow-harness/loose/") {
		base := path.Base(clean)
		if idx := strings.LastIndexByte(base, '_'); idx > 0 {
			return base[:idx]
		}
		return base
	}
	base := path.Base(clean)
	if base == "." || base == "/" {
		return ""
	}
	if base == adapterDirectory {
		parent := path.Base(path.Dir(clean))
		if parent != "." && parent != "/" && parent != "" {
			return parent
		}
	}
	return base
}

// BundleImportPath returns the Go package imported for a resolved @require.
// Bare external targets follow the nexssflow adapter convention; local module
// packages without an adapter directory may expose their bundle at the target.
func BundleImportPath(r Requirement) string {
	if r.PackagePath != "" {
		return r.PackagePath
	}
	if r.IsLoose {
		return r.Import
	}
	base := strings.TrimSuffix(r.Import, "/")
	if base == "" {
		return ""
	}
	if HasBundleAdapterSuffix(base) {
		return base
	}
	// Flow's own extension packages expose Bundle at the package root. They are
	// not third-party repositories using the /nexssflow adapter convention.
	if r.Version != "" && strings.HasPrefix(base, flowExtensionPrefix) && len(base) > len(flowExtensionPrefix) {
		return base
	}
	if r.IsLocal() {
		if !HasGoFiles(filepath.Join(r.LocalPath, adapterDirectory)) && HasGoFiles(r.LocalPath) {
			return base
		}
	}
	return base + "/" + adapterDirectory
}

// HasBundleAdapterSuffix reports whether an import path already names a
// conventional nexssflow adapter package.
func HasBundleAdapterSuffix(importPath string) bool {
	clean := strings.TrimSuffix(strings.ReplaceAll(importPath, `\`, "/"), "/")
	segment := clean
	if _, suffix, ok := strings.CutLast(clean, "/"); ok {
		segment = suffix
	}
	return segment == adapterDirectory || strings.HasPrefix(segment, adapterDirectory+"_")
}
