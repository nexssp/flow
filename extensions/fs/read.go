package fs

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"iter"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xfs"
)

const (
	readBufferSize       = 64 * 1024
	maxTextLineBytes     = 16 * 1024 * 1024
	maxTextScannerBytes  = maxTextLineBytes + 2 // allow the CRLF delimiter
	defaultTextFileBytes = int64(64 << 20)
	maxTextFileBytes     = int64(256 << 20)
)

// readBufferPool amortizes the read buffer across Read invocations.
var readBufferPool = sync.Pool{
	New: func() any {
		buf := make([]byte, readBufferSize)
		return &buf
	},
}

// FileContent is FileMeta plus the file body. fs.read replaces the
// stream item type from FileMeta to FileContent.
type FileContent struct {
	FileMeta
	Content []byte
}

// ReadConfig controls fs.read.
type ReadConfig struct {
	RootDir string `json:"root_dir,omitempty"`
	// MaxBytes bounds both the scanned file and the returned bytes. Zero uses
	// the 64 MiB default; values above 256 MiB are rejected.
	MaxBytes int64 `json:"max_bytes,omitempty"`
	// Lines restricts the content to line ranges. Accepted forms:
	//
	//	"10"       single line
	//	"10-20"    inclusive range
	//	"10-"      from line 10 to end
	//	"1,3,5-7"  union of ranges
	//
	// Empty means the whole file.
	Lines string `json:"lines" cli:"lines"`
}

type lineRange struct {
	start int
	end   int // -1 = to end of file
}

// Read returns a stream operator that loads each file's bytes (or a
// selected subset of lines) into FileContent.
func Read(cfg ReadConfig) action.StreamOp[FileMeta, FileContent] {
	ranges, parseErr := parseLineRanges(cfg.Lines)
	if parseErr != nil {
		return func(iter.Seq2[FileMeta, error]) iter.Seq2[FileContent, error] {
			return func(yield func(FileContent, error) bool) {
				yield(FileContent{}, xerr.Validation("fs.read: "+parseErr.Error(), parseErr))
			}
		}
	}
	limit := cfg.MaxBytes
	if limit == 0 {
		limit = defaultTextFileBytes
	}
	if limit < 0 || limit > maxTextFileBytes {
		return func(iter.Seq2[FileMeta, error]) iter.Seq2[FileContent, error] {
			return func(yield func(FileContent, error) bool) {
				yield(FileContent{}, xerr.Validation(fmt.Sprintf(
					"fs.read: max_bytes must be between 1 and %d", maxTextFileBytes,
				)))
			}
		}
	}

	return func(up iter.Seq2[FileMeta, error]) iter.Seq2[FileContent, error] {
		return func(yield func(FileContent, error) bool) {
			bufPtr, ok := readBufferPool.Get().(*[]byte)
			if !ok {
				// Unreachable: readBufferPool.New always returns
				// *[]byte. Defensive guard so a future pool change
				// cannot panic here.
				fallback := make([]byte, readBufferSize)
				bufPtr = &fallback
			}
			buf := *bufPtr
			defer readBufferPool.Put(bufPtr)
			roots := &readRootCache{}
			defer func() { _ = roots.Close() }()

			for meta, err := range up {
				if err != nil {
					yield(FileContent{}, err)
					return
				}

				path, rootDir := meta.Path, cfg.RootDir
				if meta.RootPath != "" {
					path, rootDir = meta.RelPath, meta.RootPath
				}
				content, readErr := readFileContentAtWithRoots(path, rootDir, ranges, buf, limit, roots)
				if readErr != nil {
					if !yield(FileContent{}, xerr.Internal("fs.read: "+meta.RelPath, readErr)) {
						return
					}
					continue
				}

				if !yield(FileContent{FileMeta: meta, Content: content}, nil) {
					return
				}
			}
		}
	}
}

func ReadOperator() action.NamedOperator {
	return action.NewOperator("fs.read", Read)
}

func readSmallFile(reader io.Reader, scratch []byte) ([]byte, error) {
	n, err := io.ReadFull(reader, scratch)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return bytes.Clone(scratch[:n]), nil
	}
	if err != nil {
		return nil, err
	}
	content := bytes.Clone(scratch[:n])
	remainder, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	return append(content, remainder...), nil
}

// readFileContent loads either the full file or the requested line
// ranges. Full reads reuse scratch when the file fits; line-range
// reads always allocate the result buffer.
func readFileContent(path string, ranges []lineRange, scratch []byte) ([]byte, error) {
	return readFileContentAt(path, "", ranges, scratch)
}

func readFileContentAt(path, trustedRoot string, ranges []lineRange, scratch []byte) ([]byte, error) {
	return readFileContentAtWithRoots(path, trustedRoot, ranges, scratch, defaultTextFileBytes, nil)
}

func readFileContentAtWithRoots(
	path, trustedRoot string,
	ranges []lineRange,
	scratch []byte,
	limit int64,
	roots *readRootCache,
) ([]byte, error) {
	rootDir, rel := trustedRoot, path
	if rootDir == "" {
		abs, e := filepath.Abs(path)
		if e != nil {
			return nil, e
		}
		rootDir, rel = filepath.Dir(abs), filepath.Base(abs)
	}
	clean, err := xfs.Rel(rel)
	if err != nil {
		return nil, err
	}
	var root *xfs.Root
	if roots == nil {
		root, err = xfs.OpenRoot(rootDir)
		if err != nil {
			return nil, err
		}
		defer root.Close()
	} else {
		root, err = roots.open(rootDir)
		if err != nil {
			return nil, err
		}
	}
	return readFileContentFromRoot(root, clean, ranges, scratch, limit)
}

// readRootCache retains at most one rooted directory handle while a read stream
// advances. File walks normally share one root; heterogeneous directory
// streams close the previous root instead of accumulating open descriptors.
type readRootCache struct {
	key  string
	root *xfs.Root
}

func (cache *readRootCache) open(rootDir string) (*xfs.Root, error) {
	key := filepath.Clean(rootDir)
	if cache.root != nil && cache.key == key {
		return cache.root, nil
	}
	if cache.root != nil {
		closeErr := cache.root.Close()
		cache.root = nil
		cache.key = ""
		if closeErr != nil {
			return nil, fmt.Errorf("close read root: %w", closeErr)
		}
	}
	root, err := xfs.OpenRoot(rootDir)
	if err != nil {
		return nil, err
	}
	cache.key = key
	cache.root = root
	return root, nil
}

func (cache *readRootCache) Close() error {
	if cache == nil || cache.root == nil {
		return nil
	}
	root := cache.root
	cache.root = nil
	cache.key = ""
	return root.Close()
}

func readFileContentFromRoot(root *xfs.Root, clean string, ranges []lineRange, scratch []byte, limit int64) ([]byte, error) {
	file, err := root.Open(clean)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	if len(ranges) == 0 {
		if info, statErr := file.Stat(); statErr == nil && info.Size() <= int64(len(scratch)) {
			content, readErr := readSmallFile(io.LimitReader(file, limit+1), scratch)
			if readErr != nil {
				return nil, readErr
			}
			if int64(len(content)) > limit {
				return nil, textFileLimitError("file", limit)
			}
			return content, nil
		}
		return readBounded(file, limit)
	}

	var result bytes.Buffer
	scanner, consumed := newBoundedScanner(file, limit)
	lineNo := 0
	for scanner.Scan() {
		if consumed.bytes > limit {
			return nil, textFileLimitError("file", limit)
		}
		lineNo++
		line := scanner.Bytes()
		if err := checkTextLineLimit(line); err != nil {
			return nil, err
		}
		if isLineIncluded(lineNo, ranges) {
			if int64(result.Len())+int64(len(line))+1 > limit {
				return nil, textFileLimitError("selected lines", limit)
			}
			result.Write(line)
			result.WriteByte('\n')
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if consumed.bytes > limit {
		return nil, textFileLimitError("file", limit)
	}
	return result.Bytes(), nil
}

func readBounded(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, textFileLimitError("file", limit)
	}
	return b, nil
}

func textFileLimitError(subject string, limit int64) error {
	return fmt.Errorf("%s exceeds %d-byte limit", subject, limit)
}

type countedReader struct {
	reader io.Reader
	bytes  int64
}

func (r *countedReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.bytes += int64(n)
	return n, err
}

func newBoundedScanner(reader io.Reader, limit int64) (*bufio.Scanner, *countedReader) {
	consumed := &countedReader{reader: io.LimitReader(reader, limit+1)}
	scanner := bufio.NewScanner(consumed)
	scanner.Buffer(make([]byte, readBufferSize), maxTextScannerBytes)
	return scanner, consumed
}

func checkTextLineLimit(line []byte) error {
	if len(line) > maxTextLineBytes {
		return errors.New("line exceeds 16 MiB limit")
	}
	return nil
}

func isLineIncluded(line int, ranges []lineRange) bool {
	for _, r := range ranges {
		if line >= r.start && (r.end == -1 || line <= r.end) {
			return true
		}
	}
	return false
}

// parseLineRanges parses the "10,20-30,40-" spec into a slice of
// lineRange. Invalid entries are reported as an error.
func parseLineRanges(spec string) ([]lineRange, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, nil
	}

	var ranges []lineRange
	for part := range strings.SplitSeq(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		dash := strings.IndexByte(part, '-')
		if dash < 0 {
			line, err := strconv.Atoi(part)
			if err != nil || line < 1 {
				return nil, errors.New("invalid line number: " + part)
			}
			ranges = append(ranges, lineRange{start: line, end: line})
			continue
		}

		startText := strings.TrimSpace(part[:dash])
		endText := strings.TrimSpace(part[dash+1:])

		start, err := strconv.Atoi(startText)
		if err != nil || start < 1 {
			return nil, errors.New("invalid line start: " + startText)
		}

		end := -1
		if endText != "" {
			end, err = strconv.Atoi(endText)
			if err != nil || end < start {
				return nil, errors.New("invalid line end in range " + part)
			}
		}
		ranges = append(ranges, lineRange{start: start, end: end})
	}
	return ranges, nil
}
