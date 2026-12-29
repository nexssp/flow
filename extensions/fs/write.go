package fs

import (
	"errors"
	"fmt"
	"iter"
	"os"
	"path/filepath"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xfs"
)

// WriteConfig controls fs.write.
type WriteConfig struct {
	Dir       string `json:"dir"       cli:"dir,d"`
	Mode      uint32 `json:"mode"      cli:"mode"`
	Overwrite bool   `json:"overwrite" cli:"overwrite"`
}

// Write persists each FileContent under Dir, preserving RelPath. It is
// the per-item counterpart to out.file, which aggregates the whole
// stream into one file.
//
// RelPath is validated through xfs.Rel and all file operations use
// xfs.Root so symlinks cannot escape Dir.
func Write(cfg WriteConfig) action.StreamOp[FileContent, FileContent] {
	if cfg.Dir == "" {
		cfg.Dir = "."
	}
	if cfg.Mode == 0 {
		cfg.Mode = 0o600
	}
	overwrite := cfg.Overwrite

	return func(up iter.Seq2[FileContent, error]) iter.Seq2[FileContent, error] {
		return func(yield func(FileContent, error) bool) {
			var root *xfs.Root
			closeRoot := func() error {
				if root == nil {
					return nil
				}
				closeErr := root.Close()
				root = nil
				return closeErr
			}
			defer func() { _ = closeRoot() }() //nolint:errcheck // Fallback cleanup; reported paths close explicitly.
			fail := func(itemErr error) {
				if closeErr := closeRoot(); closeErr != nil {
					itemErr = errors.Join(itemErr, xerr.Internal("fs.write: close root", closeErr))
				}
				yield(FileContent{}, itemErr)
			}
			for item, err := range up {
				if err != nil {
					fail(err)
					return
				}

				rel := item.RelPath
				if rel == "" {
					rel = filepath.Base(item.Path)
				}

				clean, relErr := xfs.Rel(rel)
				if relErr != nil {
					fail(xerr.Validation("fs.write: "+rel, relErr))
					return
				}

				if root == nil {
					if mkdirErr := os.MkdirAll(cfg.Dir, 0o755); mkdirErr != nil {
						fail(xerr.Internal("fs.write: mkdir", mkdirErr))
						return
					}
					root, err = xfs.OpenRoot(cfg.Dir)
					if err != nil {
						fail(xerr.Internal("fs.write: root", err))
						return
					}
				}
				if writeErr := writeOneRoot(root, clean, item.Content, os.FileMode(cfg.Mode), overwrite); writeErr != nil {
					fail(writeErr)
					return
				}

				if !yield(item, nil) {
					_ = closeRoot() //nolint:errcheck // Iterator contract forbids yielding an error after downstream stopped.
					return
				}
			}
			if closeErr := closeRoot(); closeErr != nil {
				yield(FileContent{}, xerr.Internal("fs.write: close root", closeErr))
			}
		}
	}
}

func WriteOperator() action.NamedOperator {
	return action.NewOperator("fs.write", Write)
}

func writeOneRoot(root *xfs.Root, rel string, content []byte, mode os.FileMode, overwrite bool) error {
	if parent := filepath.Dir(rel); parent != "." {
		if mkdirErr := root.MkdirAll(parent, 0o755); mkdirErr != nil {
			return xerr.Internal("fs.write: mkdir", mkdirErr)
		}
	}
	if overwrite {
		if err := root.WriteFileAtomicPreserveMode(rel, content, mode); err != nil {
			message := "fs.write: overwrite " + rel
			kind := xerr.KindFrom(err)
			if kind == xerr.KindValidation {
				return xerr.Validation(message, err)
			}
			if kind == xerr.KindInternal {
				return xerr.Internal(message, err)
			}
			return err
		}
		return nil
	}

	flags := os.O_CREATE | os.O_WRONLY | os.O_EXCL

	file, openErr := root.OpenFile(rel, flags, mode)
	if openErr != nil {
		if errors.Is(openErr, os.ErrExist) {
			return xerr.Conflict(fmt.Sprintf("fs.write: %q already exists (set overwrite: true to replace it)", rel), openErr)
		}
		return xerr.Internal("fs.write: open "+rel, openErr)
	}

	_, writeErr := file.Write(content)
	closeErr := file.Close()

	if writeErr != nil {
		return xerr.Internal("fs.write: write "+rel, writeErr)
	}
	if closeErr != nil {
		return xerr.Internal("fs.write: close "+rel, closeErr)
	}
	return nil
}
