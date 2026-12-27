package runner

import (
	"errors"
	"maps"

	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xfile"

	"github.com/nexssp/flow/internal/maputil"
)

// GeneratedFileReference constructs an xfile.Ref from static embed metadata
// without pulling the Flow parser or the embed bundle into a generated binary.
func GeneratedFileReference(provider, id, version, expectedDigest string, expectedSize int64) xfile.Ref {
	return xfile.Ref{
		Provider:       xfile.Provider(provider),
		ID:             xfile.ID(id),
		Version:        xfile.Version(version),
		ExpectedSize:   xfile.ExpectedSize(expectedSize),
		ExpectedDigest: xfile.ExpectedDigest(expectedDigest),
	}
}

// GeneratedValuePath resolves a whole-value reference (empty path) or a
// map-scoped path against a generated action's current input.
func GeneratedValuePath(input any, reference string) any {
	if reference == "" {
		return input
	}
	values, ok := input.(map[string]any)
	if !ok {
		return nil
	}
	value, _ := maputil.LookupPath(values, reference)
	return value
}

// GeneratedValueMergeObject merges one nested object spread into target.
func GeneratedValueMergeObject(target map[string]any, value any) error {
	object, ok := generatedValueObject(value)
	if !ok {
		return errors.New("object spread must resolve to an object")
	}
	maps.Copy(target, object)
	return nil
}

// GeneratedValueMergeArguments merges one top-level argument-map spread into
// target.
func GeneratedValueMergeArguments(target map[string]any, value any) error {
	object, ok := generatedValueObject(value)
	if !ok {
		return xerr.Validation("argument-map spread must resolve to an object")
	}
	maps.Copy(target, object)
	return nil
}

// GeneratedValueMergeMissingArguments merges one spread source only for keys
// not already present, matching stream parameter precedence.
func GeneratedValueMergeMissingArguments(target map[string]any, value any) error {
	object, ok := generatedValueObject(value)
	if !ok {
		return xerr.Validation("argument-map spread must resolve to an object")
	}
	for key, item := range object {
		if _, exists := target[key]; !exists {
			target[key] = item
		}
	}
	return nil
}

func generatedValueObject(value any) (map[string]any, bool) {
	switch current := value.(type) {
	case map[string]any:
		return current, true
	case map[string]string:
		out := make(map[string]any, len(current))
		for key, item := range current {
			out[key] = item
		}
		return out, true
	default:
		return nil, false
	}
}
