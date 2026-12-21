package io

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xtest/ktest"
)

func TestWriteFileActionWritesRawTextAndPassesInput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "output.md")
	input := map[string]any{"path": path, "text": "# Context\n\nno trailing newline"}

	got, err := WriteFileAction.DoAny(context.Background(), input)
	ktest.RequireNoError(t, err)
	passedThrough, ok := got.(map[string]any)
	ktest.RequireCondition(t, ok, "WriteFileAction result type = %T, want map[string]any", got)
	ktest.RequireEqual(t, passedThrough, input)

	data, err := os.ReadFile(path)
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, string(data), "# Context\n\nno trailing newline")
}

func TestWriteFileActionReplacesExistingFileAtomically(t *testing.T) {
	path := filepath.Join(t.TempDir(), "output.md")
	ktest.RequireNoError(t, os.WriteFile(path, []byte("old"), 0o600))

	_, err := WriteFileAction.DoAny(context.Background(), map[string]any{"path": path, "text": "new"})
	ktest.RequireNoError(t, err)

	data, err := os.ReadFile(path)
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, string(data), "new")
}

func TestWriteFileActionRejectsInvalidPathOrText(t *testing.T) {
	dir := t.TempDir()
	for _, input := range []map[string]any{
		{},
		{"path": "", "text": "text"},
		{"path": "  ", "text": "text"},
		{"path": 42, "text": "text"},
		{"path": filepath.Join(dir, "out.md")},
		{"path": filepath.Join(dir, "out.md"), "text": nil},
		{"path": filepath.Join(dir, "out.md"), "text": 42},
	} {
		_, err := WriteFileAction.DoAny(context.Background(), input)
		ktest.RequireNotNil(t, err)
		ktest.RequireEqual(t, xerr.KindFrom(err), xerr.KindBadRequest)
	}
}

func TestWriteFileActionRejectsDirectoryDestination(t *testing.T) {
	dir := t.TempDir()
	_, err := WriteFileAction.DoAny(context.Background(), map[string]any{"path": dir, "text": "text"})
	ktest.RequireNotNil(t, err)
	ktest.RequireCondition(t, strings.Contains(err.Error(), "io.write_file"), "error should identify action: %v", err)
}
