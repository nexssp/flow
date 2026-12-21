package fs

import (
	"bytes"
	"context"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"
)

func TestRedactSecretsAction(t *testing.T) {
	input := "token = \"abcdefghijklmnopqrstuvwx\"\n"
	got, err := redactSecretsText(context.Background(), RedactSecretsRequest{Text: input})
	ktest.RequireNoError(t, err)
	ktest.RequireCondition(t, bytes.Contains([]byte(got), []byte("[REDACTED_CREDENTIAL]")), "secret was not redacted")
	ktest.RequireCondition(t, !bytes.Contains([]byte(got), []byte("abcdefghijklmnopqrstuvwx")), "secret leaked")

	kept, err := redactSecretsText(context.Background(), RedactSecretsRequest{Text: input, Disabled: true})
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, kept, input)
}

func TestRedactSecretsPreservesMetadataAndRedactsContent(t *testing.T) {
	original := []byte("token = \"abcdefghijklmnopqrstuvwx\"\n")
	content := append([]byte(nil), original...)
	item := FileContent{
		FileMeta{Path: "config.txt", RelPath: "config.txt", Size: int64(len(content))},
		content,
	}
	upstream := func(yield func(FileContent, error) bool) {
		yield(item, nil)
	}
	var got FileContent
	count := 0
	for result, err := range RedactSecretsStream(RedactSecretsConfig{})(upstream) {
		ktest.RequireNoError(t, err)
		got = result
		count++
	}
	ktest.RequireEqual(t, count, 1)
	ktest.RequireEqual(t, got.Path, item.Path)
	ktest.RequireEqual(t, got.RelPath, item.RelPath)
	ktest.RequireEqual(t, got.Size, item.Size)
	ktest.RequireCondition(t, bytes.Contains(got.Content, []byte("[REDACTED_CREDENTIAL]")), "secret was not redacted")
	ktest.RequireCondition(t, !bytes.Contains(got.Content, []byte("abcdefghijklmnopqrstuvwx")), "secret leaked")
}

func TestRedactSecretsReusesCleanContent(t *testing.T) {
	content := []byte("func main() { println(\"clean\") }\n")
	got := RedactSecrets(content)
	ktest.RequireCondition(t, bytes.Equal(got, content), "clean content changed")
	ktest.RequireCondition(t, &got[0] == &content[0], "clean content was copied")
}

func TestRedactSecretsDoesNotMutateInput(t *testing.T) {
	content := []byte("token = \"abcdefghijklmnopqrstuvwx\"\n")
	original := append([]byte(nil), content...)
	got := RedactSecrets(content)
	ktest.RequireCondition(t, bytes.Equal(content, original), "input bytes were mutated")
	ktest.RequireCondition(t, !bytes.Equal(got, content), "secret was not redacted")
}

func BenchmarkRedactSecretsClean(b *testing.B) {
	content := bytes.Repeat([]byte("func handler() error { return nil }\n"), 4096)
	b.ReportAllocs()
	b.SetBytes(int64(len(content)))
	for range b.N {
		if got := RedactSecrets(content); len(got) != len(content) {
			b.Fatal("unexpected length")
		}
	}
}

func BenchmarkRedactSecretsWithSecret(b *testing.B) {
	content := append(bytes.Repeat([]byte("clean source line with ordinary words\n"), 2048),
		[]byte("token = \"abcdefghijklmnopqrstuvwx\"\n")...)
	b.ReportAllocs()
	b.SetBytes(int64(len(content)))
	for range b.N {
		if got := RedactSecrets(content); !bytes.Contains(got, []byte("[REDACTED_CREDENTIAL]")) {
			b.Fatal("secret was not redacted")
		}
	}
}

func BenchmarkRedactSecretsKeywordOnly(b *testing.B) {
	content := append(bytes.Repeat([]byte("clean source line with ordinary words\n"), 2048),
		[]byte("// token handling in this comment is not an assignment\n")...)
	b.ReportAllocs()
	b.SetBytes(int64(len(content)))
	for range b.N {
		if got := RedactSecrets(content); len(got) != len(content) {
			b.Fatal("unexpected length")
		}
	}
}
