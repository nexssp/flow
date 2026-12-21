package fs

import (
	"fmt"
	"iter"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
)

// BudgetConfig limits how many files and input bytes pass through a stream.
// Zero disables the corresponding limit.
type BudgetConfig struct {
	MaxFiles int   `json:"max_files,omitempty"`
	MaxBytes int64 `json:"max_bytes,omitempty"`
}

// Budget fails before downstream reading when either metadata limit is exceeded.
func Budget(cfg BudgetConfig) action.StreamOp[FileMeta, FileMeta] {
	return func(up iter.Seq2[FileMeta, error]) iter.Seq2[FileMeta, error] {
		return func(yield func(FileMeta, error) bool) {
			count := 0
			var total int64
			for meta, err := range up {
				if err != nil {
					yield(FileMeta{}, err)
					return
				}
				count++
				if cfg.MaxFiles > 0 && count > cfg.MaxFiles {
					yield(FileMeta{}, xerr.Validation(fmt.Sprintf(
						"fs.budget: file count exceeds max_files %d", cfg.MaxFiles)))
					return
				}
				total += meta.Size
				if cfg.MaxBytes > 0 && total > cfg.MaxBytes {
					yield(FileMeta{}, xerr.Validation(fmt.Sprintf(
						"fs.budget: input size exceeds max_bytes %d", cfg.MaxBytes)))
					return
				}
				if !yield(meta, nil) {
					return
				}
			}
		}
	}
}

func BudgetOperator() action.NamedOperator {
	return action.NewOperator("fs.budget", Budget)
}
