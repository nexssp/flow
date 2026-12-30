package io

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xfs"
)

// WriteFileAction writes raw text atomically to a file and passes its input
// through. Existing regular files keep their permission bits.
var WriteFileAction = action.New("io.write_file", writeFileInput).
	Description("Write rendered text atomically to a file and pass the input through").
	Tag("io", "file", "text", "preserves_input").
	Build()

func writeFileInput(_ context.Context, input map[string]any) (map[string]any, error) {
	path, ok := input["path"].(string)
	if !ok || strings.TrimSpace(path) == "" {
		return nil, xerr.BadRequest("io.write_file: path must be a non-empty string")
	}
	text, ok := input["text"].(string)
	if !ok {
		return nil, xerr.BadRequest("io.write_file: text must be a string")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, xerr.Internal(fmt.Sprintf("io.write_file: create parent directory for %q: %v", path, err), err)
	}
	if err := xfs.WriteFileAtomicPreserveMode(path, []byte(text), 0o644); err != nil {
		return nil, xerr.Internal(fmt.Sprintf("io.write_file: write %q: %v", path, err), err)
	}
	return input, nil
}
