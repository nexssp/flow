package fs

import (
	"bufio"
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
// fmt.Sprint or Stringer.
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

			file, openErr := openOutFile(cfg)
			if openErr != nil {
				var zero T
				yield(zero, openErr)
				return
			}

			err := writeOutStream(file, up, cfg.FlushEach, yield)
			if err != nil {
				var zero T
				yield(zero, err)
			}
		}
	}
}

func OutFileOperator() action.NamedOperator {
	return action.NewOperator("out.file", OutFile[FileContent])
}

func openOutFile(cfg OutFileConfig) (*os.File, error) {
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
	defer root.Close()
	if parent := filepath.Dir(rel); parent != "." {
		if mkdirErr := root.MkdirAll(parent, 0o755); mkdirErr != nil {
			return nil, xerr.Internal("out.file: mkdir", mkdirErr)
		}
	}
	flags := os.O_CREATE | os.O_WRONLY
	if cfg.Append {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	file, err := root.OpenFile(rel, flags, 0o600)
	if err != nil {
		return nil, xerr.Internal("out.file: open", err)
	}
	return file, nil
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
