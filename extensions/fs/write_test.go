package fs

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xtest/ktest"
)

func TestWriteCreatesNestedFile(t *testing.T) {
	root := filepath.Join(t.TempDir(), "output")
	fileMeta := FileMeta{RelPath: filepath.Join("nested", "result.txt")}
	writeFile := FileContent{FileMeta: fileMeta, Content: []byte("written")}

	for _, err := range Write(WriteConfig{Dir: root})(sliceSeq([]FileContent{writeFile})) {
		ktest.RequireNoError(t, err)
	}

	got, err := os.ReadFile(filepath.Join(root, "nested", "result.txt"))
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, string(got), "written")
}

func TestWriteDoesNotCreateOutputDirectoryBeforeAnItem(t *testing.T) {
	errStream := func(yield func(FileContent, error) bool) {
		yield(FileContent{}, errors.New("upstream failed"))
	}
	for name, upstream := range map[string]func(func(FileContent, error) bool){
		"empty":          func(func(FileContent, error) bool) {},
		"upstream-error": errStream,
	} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "must-not-exist")
			for range Write(WriteConfig{Dir: root})(upstream) {
			}
			if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("fs.write created output directory for %s stream: %v", name, err)
			}
		})
	}
}

func TestWriteOverwritePreservesExistingMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not expose POSIX permission bits")
	}
	root := t.TempDir()
	path := filepath.Join(root, "result.txt")
	ktest.RequireNoError(t, os.WriteFile(path, []byte("original"), 0o600))
	ktest.RequireNoError(t, os.Chmod(path, 0o640))

	ktest.RequireNoError(t, writeTestFile(root, "result.txt", true, "replacement"))
	got, err := os.ReadFile(path)
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, string(got), "replacement")
	info, err := os.Stat(path)
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, info.Mode().Perm(), os.FileMode(0o640))
	entries, err := os.ReadDir(root)
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, len(entries), 1)
}

func TestWriteDoesNotOverwriteWithoutFlag(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "result.txt")
	ktest.RequireNoError(t, os.WriteFile(path, []byte("original"), 0o600))

	err := writeTestFile(root, "result.txt", false, "replacement")
	ktest.RequireErrorContains(t, err, "fs.write")

	got, err := os.ReadFile(path)
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, string(got), "original")
}

func TestWriteRejectsSymlinkedParentEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	err := writeTestFile(root, filepath.Join("escape", "pwned.txt"), true, "outside")
	ktest.RequireErrorContains(t, err, "fs.write")

	_, err = os.Stat(filepath.Join(outside, "pwned.txt"))
	ktest.RequireCondition(t, errors.Is(err, os.ErrNotExist), "symlink target was written: %v", err)
}

func TestWriteRejectsSymlinkedFileEscape(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	ktest.RequireNoError(t, os.WriteFile(outside, []byte("original"), 0o600))
	if err := os.Symlink(outside, filepath.Join(root, "link.txt")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	err := writeTestFile(root, "link.txt", true, "replacement")
	ktest.RequireErrorContains(t, err, "fs.write")
	ktest.RequireEqual(t, xerr.KindFrom(err), xerr.KindValidation)

	got, err := os.ReadFile(outside)
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, string(got), "original")
}

func TestOutFileRejectsSymlinkAndDirectoryTargets(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	ktest.RequireNoError(t, os.WriteFile(outside, []byte("secret"), 0o600))
	if err := os.Symlink(outside, filepath.Join(root, "link.txt")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if _, err := openOutFile(OutFileConfig{Path: "link.txt", Dir: root}); err == nil {
		t.Fatal("out.file accepted a symlink destination")
	}
	got, err := os.ReadFile(outside)
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, string(got), "secret")

	ktest.RequireNoError(t, os.Mkdir(filepath.Join(root, "directory"), 0o700))
	if _, err := openOutFile(OutFileConfig{Path: "directory", Dir: root}); err == nil {
		t.Fatal("out.file accepted a directory destination")
	}
}

func writeTestFile(root, relativePath string, overwrite bool, content string) error {
	fileMeta := FileMeta{RelPath: relativePath}
	item := FileContent{FileMeta: fileMeta, Content: []byte(content)}
	for _, err := range Write(WriteConfig{Dir: root, Overwrite: overwrite})(sliceSeq([]FileContent{item})) {
		if err != nil {
			return err
		}
	}
	return nil
}

func TestOutFileRejectsAbsoluteAndTraversalPaths(t *testing.T) {
	for _, path := range []string{"../escape.txt", filepath.Join(t.TempDir(), "absolute.txt")} {
		if _, err := openOutFile(OutFileConfig{Path: path, Dir: t.TempDir()}); err == nil {
			t.Errorf("accepted unsafe output path %q", path)
		}
	}
}
