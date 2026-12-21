package fs

import (
	"iter"

	"github.com/nexssp/kernel/action"
)

type RedactSecretsConfig struct{}

// RedactSecretsStream redacts recognized secret values from each file body and
// preserves its metadata. Clean files pass through without copying their bytes.
func RedactSecretsStream(_ RedactSecretsConfig) action.StreamOp[FileContent, FileContent] {
	return func(up iter.Seq2[FileContent, error]) iter.Seq2[FileContent, error] {
		return func(yield func(FileContent, error) bool) {
			for item, err := range up {
				if err != nil {
					yield(FileContent{}, err)
					return
				}
				item.Content = RedactSecrets(item.Content)
				if !yield(item, nil) {
					return
				}
			}
		}
	}
}

func RedactSecretsOperator() action.NamedOperator {
	return action.NewOperator("fs.redact_secrets", RedactSecretsStream)
}
