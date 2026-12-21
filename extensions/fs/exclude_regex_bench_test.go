package fs

import (
	"regexp"
	"testing"
)

const sensitiveRegexBenchmark = `(?i)(^|/)(\.env[^/]*|\.npmrc|\.netrc|\.pypirc|authorized_keys|known_hosts|credentials?|secrets?|tokens?)$|(^|/)id_(rsa|ed25519|ecdsa|dsa)[^/]*$|\.(cer|crt|jks|key|keystore|p12|pfx|pem)$|(^|/)[^/]*(credential|secret|private[-_]?key|service-account)[^/]*\.(cfg|conf|ini|json|json5|jsonc|properties|toml|xml|yaml|yml)$|(^|/)\.(aws|azure|kube|ssh)(/|$)|(^|/)(credentials?|secrets?)/[^/]+\.(cfg|conf|ini|json|json5|jsonc|properties|toml|xml|yaml|yml)$|(^|/)\.config/gcloud(/|$)`

func BenchmarkSensitiveRegexMatch(b *testing.B) {
	re := regexp.MustCompile(sensitiveRegexBenchmark)
	paths := []string{
		"src/internal/app.go",
		"cmd/server/main.go",
		"config/.env.production",
		"docs/guide.md",
		"package.json",
	}
	b.ReportAllocs()
	for b.Loop() {
		for _, path := range paths {
			_ = re.MatchString(path)
		}
	}
}

func BenchmarkExcludeRegexStreamStep(b *testing.B) {
	op := ExcludeRegex(ExcludeRegexConfig{Pattern: sensitiveRegexBenchmark})
	items := make([]FileMeta, 3000)
	for i := range items {
		items[i] = FileMeta{RelPath: "src/internal/app.go"}
	}
	up := func(yield func(FileMeta, error) bool) {
		for _, item := range items {
			if !yield(item, nil) {
				return
			}
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		for item, err := range op(up) {
			_ = item
			if err != nil {
				b.Fatal(err)
			}
		}
	}
}
