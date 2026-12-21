package io

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"
)

func TestReadFilePreservesExactText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prompt.md")
	want := "focus on API\n\n  keep indentation\n"
	ktest.RequireNoError(t, os.WriteFile(path, []byte(want), 0o600))
	got, err := readFile(context.Background(), ReadFileRequest{Path: path})
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, got.Content, want)
	ktest.RequireEqual(t, got.Bytes, len(want))
}
