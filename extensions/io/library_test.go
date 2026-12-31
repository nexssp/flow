package io

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/compiler"
)

func TestFixtures_EmbeddedAndDescribed(t *testing.T) {
	t.Parallel()

	bundle := Bundle(nil)

	var found int
	err := fs.WalkDir(bundle.Fixtures, "nflows", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".nflow") {
			return nil
		}
		body, err := fs.ReadFile(bundle.Fixtures, path)
		if err != nil {
			return err
		}
		ktest.RequireStringContains(t, string(body), "@description")
		ktest.RequireStringContains(t, string(body), "io.")
		found++
		return nil
	})
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, found, 3)
}

func TestBundle_DeclaresTypedIOArguments(t *testing.T) {
	bundle := Bundle(nil)
	runtimeBundle := RuntimeBundle(nil)
	for name, schemas := range map[string]map[string][]compiler.ArgFieldSpec{
		"Bundle":        bundle.ArgSchemas,
		"RuntimeBundle": runtimeBundle.ArgSchemas,
	} {
		t.Run(name, func(t *testing.T) {
			ktest.RequireEqual(t, schemas["io.read_file"], []compiler.ArgFieldSpec{
				{Name: "path", Kind: compiler.ArgString},
			})
			ktest.RequireEqual(t, schemas["io.write_file"], []compiler.ArgFieldSpec{
				{Name: "path", Kind: compiler.ArgString},
				{Name: "text", Kind: compiler.ArgString},
			})
			ktest.RequireEqual(t, schemas["io.stdin"], []compiler.ArgFieldSpec{
				{Name: "format", Kind: compiler.ArgString},
			})
		})
	}
}
