package fs

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"iter"
	"os"
	"path/filepath"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xfs"
)

// OutFileConfig controls out.file.
type OutFileConfig struct {
	Path      string `json:"path"       cli:"o,output"`
	Dir       string `json:"dir,omitempty" cli:"dir"`
	Append    bool   `json:"append"     cli:"append"`
	FlushEach bool   `json:"flush_each"`
}

// OutFile aggregates the whole stream into a single file. Content items
// (FileContent) are written byte-for-byte; everything else uses
// fmt.Sprint or Stringer. Non-append output is staged and replaces the
// destination only after successful stream completion; existing regular-file
// permission bits are preserved. Append mode writes directly. Writes are not
// synced for crash durability.
func OutFile[T any](cfg OutFileConfig) action.StreamOp[T, T] {
	return func(up iter.Seq2[T, error]) iter.Seq2[T, error] {
		return func(yield func(T, error) bool) {
			if cfg.Path == "" || cfg.Path == "-" {
				for item, err := range up {
					if !yield(item, err) {
						return
					}
				}
				return
			}

			target, openErr := openOutFile(cfg)
			if openErr != nil {
				var zero T
				yield(zero, openErr)
				return
			}

			finished := false
			defer func() {
				if !finished {
					_ = target.finish(false) //nolint:errcheck // Preserve the original panic; cleanup errors cannot replace it.
				}
			}()

			stopped := false
			streamErr := writeOutStream(target.file, up, cfg.FlushEach, func(item T, err error) bool {
				keepGoing := yield(item, err)
				if !keepGoing {
					stopped = true
				}
				return keepGoing
			})
			finishErr := target.finish(streamErr == nil && !stopped)
			finished = true
			if streamErr == nil {
				streamErr = finishErr
			} else if finishErr != nil {
				streamErr = errors.Join(streamErr, finishErr)
			}
			if streamErr != nil && !stopped {
				var zero T
				yield(zero, streamErr)
			}
		}
	}
}

func OutFileOperator() action.NamedOperator {
	return action.NewOperator("out.file", OutFile[FileContent])
}

type outFileTarget struct {
	file         io.WriteCloser
	atomicFile   *os.File
	root         *xfs.Root
	temporary    string
	destination  string
	finalMode    os.FileMode
	preserveMode bool
}

// stagedFile keeps the temp file descriptor available so finish can set its
// final permissions after the stream has been fully written.
type stagedFile struct {
	*os.File
}

func (f *stagedFile) Close() error { return nil }

func openOutFile(cfg OutFileConfig) (*outFileTarget, error) {
	dir := cfg.Dir
	if dir == "" {
		dir = "."
	}
	rel, err := xfs.Rel(cfg.Path)
	if err != nil {
		return nil, xerr.Validation("out.file: invalid output path", err)
	}
	if mkdirErr := os.MkdirAll(dir, 0o755); mkdirErr != nil {
		return nil, xerr.Internal("out.file: mkdir", mkdirErr)
	}
	root, err := xfs.OpenRoot(dir)
	if err != nil {
		return nil, xerr.Internal("out.file: root", err)
	}
	if parent := filepath.Dir(rel); parent != "." {
		if mkdirErr := root.MkdirAll(parent, 0o755); mkdirErr != nil {
			_ = root.Close()
			return nil, xerr.Internal("out.file: mkdir", mkdirErr)
		}
	}
	if cfg.Append {
		file, openErr := root.OpenFile(rel, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if openErr != nil {
			_ = root.Close()
			return nil, xerr.Internal("out.file: open", openErr)
		}
		return &outFileTarget{file: file, root: root, destination: rel}, nil
	}

	finalMode := os.FileMode(0o600)
	preserveMode := false
	if info, statErr := root.Lstat(rel); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			_ = root.Close()
			return nil, xerr.Validation("out.file: refusing symlink destination " + rel)
		}
		if !info.Mode().IsRegular() {
			_ = root.Close()
			return nil, xerr.Validation("out.file: destination is not a regular file " + rel)
		}
		finalMode = info.Mode().Perm()
		preserveMode = true
	} else if !errors.Is(statErr, os.ErrNotExist) {
		_ = root.Close()
		return nil, xerr.Internal("out.file: stat", statErr)
	}

	temporary, file, err := createAtomicTempFile(root, rel)
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	return &outFileTarget{
		file:         &stagedFile{File: file},
		atomicFile:   file,
		root:         root,
		temporary:    temporary,
		destination:  rel,
		finalMode:    finalMode,
		preserveMode: preserveMode,
	}, nil
}

func createAtomicTempFile(root *xfs.Root, destination string) (string, *os.File, error) {
	const maxAttempts = 10
	for range maxAttempts {
		suffix := make([]byte, 8)
		if _, err := rand.Read(suffix); err != nil {
			return "", nil, xerr.Internal("out.file: generate temporary name", err)
		}
		temporary := filepath.Join(filepath.Dir(destination), "."+filepath.Base(destination)+"."+hex.EncodeToString(suffix)+".tmp")
		file, err := root.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", nil, xerr.Internal("out.file: create temporary file", err)
		}
		return temporary, file, nil
	}
	return "", nil, xerr.Internal("out.file: could not create unique temporary file")
}

func (target *outFileTarget) finish(commit bool) error {
	var resultErr error
	if target.atomicFile != nil {
		if commit {
			if target.preserveMode {
				if err := target.atomicFile.Chmod(target.finalMode); err != nil {
					resultErr = xerr.Internal("out.file: set destination mode", err)
				}
			}
		}
		if err := target.atomicFile.Close(); err != nil {
			resultErr = errors.Join(resultErr, xerr.Internal("out.file: close temporary file", err))
		}
		if resultErr == nil && commit {
			if err := target.root.Rename(target.temporary, target.destination); err != nil {
				resultErr = xerr.Internal("out.file: replace destination", err)
			}
		}
		if !commit || resultErr != nil {
			if err := target.root.Remove(target.temporary); err != nil && !errors.Is(err, os.ErrNotExist) {
				resultErr = errors.Join(resultErr, xerr.Internal("out.file: remove temporary file", err))
			}
		}
	}
	if err := target.root.Close(); err != nil {
		resultErr = errors.Join(resultErr, xerr.Internal("out.file: close root", err))
	}
	return resultErr
}

func writeOutStream[T any](
	file io.WriteCloser,
	up iter.Seq2[T, error],
	flushEach bool,
	yield func(T, error) bool,
) (streamErr error) {
	writer := bufio.NewWriterSize(file, 64*1024)
	stopped := false
	defer func() {
		flushErr := writer.Flush()
		closeErr := file.Close()
		// Cleanup must not replace the first error or resume a stopped iterator.
		if streamErr != nil || stopped {
			return
		}
		if flushErr != nil {
			streamErr = xerr.Internal("out.file: flush", flushErr)
		} else if closeErr != nil {
			streamErr = xerr.Internal("out.file: close", closeErr)
		}
	}()

	for item, itemErr := range up {
		if itemErr != nil {
			return itemErr
		}
		data := itemBytes(item)
		if len(data) > 0 {
			if _, err := writer.Write(data); err != nil {
				return xerr.Internal("out.file: write", err)
			}
			if flushEach {
				if err := writer.Flush(); err != nil {
					return xerr.Internal("out.file: flush", err)
				}
			}
		}
		if !yield(item, nil) {
			stopped = true
			return nil
		}
	}
	return nil
}

// itemBytes converts a stream item into the byte slice written to
// disk. FileContent and raw []byte are written byte-for-byte.
func itemBytes(item any) []byte {
	switch v := item.(type) {
	case FileContent:
		return v.Content
	case []byte:
		return v
	case string:
		return []byte(v)
	case fmt.Stringer:
		return []byte(v.String())
	default:
		return []byte(fmt.Sprint(v))
	}
}
