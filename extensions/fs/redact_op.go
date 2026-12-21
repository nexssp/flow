package fs

import (
	"context"
	"iter"

	"github.com/nexssp/kernel/action"
)

type RedactSecretsConfig struct{}

type RedactSecretsRequest struct {
	Text     string `json:"text"`
	Disabled bool   `json:"disabled,omitempty"`
}

var RedactSecretsAction = action.New("redact.secrets", redactSecretsText).
	Description("Redact recognized secret values from rendered text, or pass it through when disabled").
	Tag("redact", "secret", "text").
	Build()

func redactSecretsText(_ context.Context, req RedactSecretsRequest) (string, error) {
	if req.Disabled || req.Text == "" {
		return req.Text, nil
	}
	return string(RedactSecrets([]byte(req.Text))), nil
}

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
