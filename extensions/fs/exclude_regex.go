package fs

import (
	"iter"
	"path/filepath"
	"regexp"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
)

// ExcludeRegexConfig is a workflow-supplied regular expression. Files whose
// slash-normalized relative path matches are dropped from the stream.
type ExcludeRegexConfig struct {
	Pattern string `json:"pattern" validate:"required"`
}

// ExcludeRegex filters file metadata using a caller-owned regular expression.
func ExcludeRegex(cfg ExcludeRegexConfig) action.StreamOp[FileMeta, FileMeta] {
	re, compileErr := regexp.Compile(cfg.Pattern)
	return func(up iter.Seq2[FileMeta, error]) iter.Seq2[FileMeta, error] {
		return func(yield func(FileMeta, error) bool) {
			if compileErr != nil {
				yield(FileMeta{}, xerr.Validation("fs.exclude_regex: invalid pattern: "+compileErr.Error()))
				return
			}
			for meta, err := range up {
				if err != nil {
					yield(FileMeta{}, err)
					return
				}
				if re.MatchString(filepath.ToSlash(meta.RelPath)) {
					continue
				}
				if !yield(meta, nil) {
					return
				}
			}
		}
	}
}

func ExcludeRegexOperator() action.NamedOperator {
	return action.NewOperator("fs.exclude_regex", ExcludeRegex)
}
