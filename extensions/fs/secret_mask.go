package fs

import (
	"bytes"
	"regexp"

	"github.com/nexssp/flow/internal/identifier"
)

var compositeSecretRegex = regexp.MustCompile(
	`(?s:(?P<privkey>-----BEGIN (?:RSA |EC |OPENSSH |DSA )?PRIVATE KEY-----.*?-----END (?:RSA |EC |OPENSSH |DSA )?PRIVATE KEY-----))` +
		`|(?P<token>\b(?:AKIA[0-9A-Z]{16}|gh[posur]_[a-zA-Z0-9]{36}|github_pat_[a-zA-Z0-9_]{82}|xox[baprs]-[0-9a-zA-Z]{10,48}|sk-ant-(?:api0[0-9]|oat01)-[a-zA-Z0-9_-]{80,}|sk-proj-[a-zA-Z0-9_]{32,}|sk-[a-zA-Z0-9]{32,}|AIzaSy[a-zA-Z0-9_-]{30,}|sk_(?:live|test)_[a-zA-Z0-9]{20,}|npm_[a-zA-Z0-9]{20,}|hf_[a-zA-Z0-9]{20,}|glpat-[a-zA-Z0-9_-]{20,}|eyJ[a-zA-Z0-9_-]{5,}\.eyJ[a-zA-Z0-9_-]{5,}\.[a-zA-Z0-9_-]{5,})\b)` +
		`|(?i:(?P<bearer>bearer\s+)(?P<bearertok>[a-zA-Z0-9_\-\.]{25,}))` +
		`|(?P<assign_prefix>(?m:^|[^a-zA-Z0-9_-]))(?P<assign_key_open>["']?)(?i:(?P<assign_key>api[_-]?key|secret|password|passwd|auth[_-]?token|token|api[_-]?token|access[_-]?token))(?P<assign_key_close>["']?)(?:(?P<assign_sep>\s*[:=]\s*["'])(?P<assign_val>[^"'\s]{8,})(?P<assign_quote>["'])|(?P<assign_unquoted_sep>\s*[:=]\s*)(?P<assign_unquoted_val>[a-zA-Z0-9_./+=:-]{20,}))` +
		`|(?P<url_user>://[^:\s/@]+:)(?P<url_pass>[^@\s/]+)(?P<url_host>@[^/\s:]+)`,
)

var (
	privKeyIdx           = compositeSecretRegex.SubexpIndex("privkey")
	tokenIdx             = compositeSecretRegex.SubexpIndex("token")
	bearerIdx            = compositeSecretRegex.SubexpIndex("bearer")
	assignPrefixIdx      = compositeSecretRegex.SubexpIndex("assign_prefix")
	assignKeyOpenIdx     = compositeSecretRegex.SubexpIndex("assign_key_open")
	assignKeyIdx         = compositeSecretRegex.SubexpIndex("assign_key")
	assignKeyCloseIdx    = compositeSecretRegex.SubexpIndex("assign_key_close")
	assignSepIdx         = compositeSecretRegex.SubexpIndex("assign_sep")
	assignValIdx         = compositeSecretRegex.SubexpIndex("assign_val")
	assignQuoteIdx       = compositeSecretRegex.SubexpIndex("assign_quote")
	assignUnquotedSepIdx = compositeSecretRegex.SubexpIndex("assign_unquoted_sep")
	assignUnquotedValIdx = compositeSecretRegex.SubexpIndex("assign_unquoted_val")
	urlUserIdx           = compositeSecretRegex.SubexpIndex("url_user")
	urlPassIdx           = compositeSecretRegex.SubexpIndex("url_pass")
	urlHostIdx           = compositeSecretRegex.SubexpIndex("url_host")
)

// MaskSecretsFast writes src with recognized secret values redacted to dst.
func MaskSecretsFast(src []byte, dst *bytes.Buffer) {
	if !mayContainSecret(src) {
		_, _ = dst.Write(src)
		return
	}
	matches := compositeSecretRegex.FindAllSubmatchIndex(src, -1)
	if len(matches) == 0 || !writeMaskedSecrets(src, dst, matches) {
		_, _ = dst.Write(src)
	}
}

// RedactSecrets returns src with recognized secret values redacted. It returns
// src without copying when there is no effective match, so clean files add
// only a single regex scan to a stream pipeline.
func RedactSecrets(src []byte) []byte {
	if !mayContainSecret(src) {
		return src
	}
	matches := compositeSecretRegex.FindAllSubmatchIndex(src, -1)
	if len(matches) == 0 {
		return src
	}
	var dst bytes.Buffer
	if !writeMaskedSecrets(src, &dst, matches) {
		return src
	}
	return dst.Bytes()
}

var secretCaseSensitiveMarkers = [][]byte{
	[]byte("PRIVATE KEY-----"),
	[]byte("AKIA"),
	[]byte("ghp_"), []byte("gho_"), []byte("ghu_"), []byte("ghs_"), []byte("ghr_"),
	[]byte("github_pat_"),
	[]byte("xoxa-"), []byte("xoxb-"), []byte("xoxp-"), []byte("xoxr-"), []byte("xoxs-"),
	[]byte("sk-ant-"), []byte("sk-proj-"), []byte("sk-"), []byte("sk_"),
	[]byte("AIzaSy"),
	[]byte("npm_"), []byte("hf_"), []byte("glpat-"), []byte("eyJ"),
}

func mayContainSecret(src []byte) bool {
	for _, marker := range secretCaseSensitiveMarkers {
		if bytes.Contains(src, marker) {
			return true
		}
	}
	if bytes.Contains(src, []byte("://")) && bytes.Contains(src, []byte("@")) {
		return true
	}
	for _, b := range src {
		if b >= 0x80 {
			return true
		}
	}
	if containsFoldASCII(src, "bearer") {
		return true
	}
	return bytes.ContainsAny(src, ":=") && containsAssignmentSecretTrigger(src)
}

var secretAssignmentKeysByInitial = func() map[byte][]string {
	keys := []string{
		"api_key", "apikey", "api-key",
		"api_token", "apitoken", "api-token",
		"secret", "password", "passwd",
		"auth_token", "authtoken", "auth-token",
		"token",
		"access_token", "accesstoken", "access-token",
	}
	grouped := make(map[byte][]string)
	for _, key := range keys {
		grouped[key[0]] = append(grouped[key[0]], key)
	}
	return grouped
}()

func containsAssignmentSecretTrigger(src []byte) bool {
	for i := range src {
		if i > 0 && isSecretKeyBoundaryByte(src[i-1]) {
			continue
		}
		for _, key := range secretAssignmentKeysByInitial[lowerASCII(src[i])] {
			end := i + len(key)
			if end > len(src) || !hasPrefixFoldASCII(src[i:end], key) {
				continue
			}
			after := end
			if after < len(src) && (src[after] == '"' || src[after] == '\'') {
				after++
			}
			for after < len(src) && isSecretAssignmentSpace(src[after]) {
				after++
			}
			if after < len(src) && (src[after] == ':' || src[after] == '=') {
				return true
			}
		}
	}
	return false
}

func hasPrefixFoldASCII(src []byte, lowerNeedle string) bool {
	if len(src) != len(lowerNeedle) {
		return false
	}
	for i := range src {
		if lowerASCII(src[i]) != lowerNeedle[i] {
			return false
		}
	}
	return true
}

func isSecretKeyBoundaryByte(b byte) bool {
	return b == '_' || b == '-' || b >= '0' && b <= '9' || lowerASCII(b) >= 'a' && lowerASCII(b) <= 'z'
}

func isSecretAssignmentSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '\f'
}

func containsFoldASCII(src []byte, lowerNeedle string) bool {
	for i := 0; i+len(lowerNeedle) <= len(src); i++ {
		if lowerASCII(src[i]) != lowerNeedle[0] {
			continue
		}
		matched := true
		for j := 1; j < len(lowerNeedle); j++ {
			if lowerASCII(src[i+j]) != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func lowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func writeMaskedSecrets(src []byte, dst *bytes.Buffer, matches [][]int) bool {
	lastIdx := 0
	changed := false
	for _, m := range matches {
		if m[2*tokenIdx] >= 0 && !hasSecretTokenBoundaries(src, m[2*tokenIdx], m[2*tokenIdx+1]) {
			continue
		}
		if m[2*assignUnquotedValIdx] >= 0 && isCodeLikeUnquotedValue(src, m[2*assignUnquotedValIdx], m[2*assignUnquotedValIdx+1]) {
			continue
		}
		if !changed {
			dst.Grow(len(src))
		}
		dst.Write(src[lastIdx:m[0]])

		switch {
		case m[2*privKeyIdx] >= 0:
			dst.WriteString("[REDACTED_KEY]")
		case m[2*tokenIdx] >= 0:
			dst.WriteString("[REDACTED_SECRET]")
		case m[2*bearerIdx] >= 0:
			dst.Write(src[m[2*bearerIdx]:m[2*bearerIdx+1]])
			dst.WriteString("[REDACTED_TOKEN]")
		case m[2*assignKeyIdx] >= 0:
			dst.Write(src[m[2*assignPrefixIdx]:m[2*assignPrefixIdx+1]])
			dst.Write(src[m[2*assignKeyOpenIdx]:m[2*assignKeyOpenIdx+1]])
			dst.Write(src[m[2*assignKeyIdx]:m[2*assignKeyIdx+1]])
			dst.Write(src[m[2*assignKeyCloseIdx]:m[2*assignKeyCloseIdx+1]])
			if m[2*assignValIdx] >= 0 {
				dst.Write(src[m[2*assignSepIdx]:m[2*assignSepIdx+1]])
				dst.WriteString("[REDACTED_CREDENTIAL]")
				dst.Write(src[m[2*assignQuoteIdx]:m[2*assignQuoteIdx+1]])
			} else {
				dst.Write(src[m[2*assignUnquotedSepIdx]:m[2*assignUnquotedSepIdx+1]])
				dst.WriteString("[REDACTED_CREDENTIAL]")
			}
		case m[2*urlPassIdx] >= 0:
			dst.Write(src[m[2*urlUserIdx]:m[2*urlUserIdx+1]])
			dst.WriteString("[REDACTED_CREDENTIAL]")
			dst.Write(src[m[2*urlHostIdx]:m[2*urlHostIdx+1]])
		default:
			dst.WriteString("[REDACTED_SECRET]")
		}
		lastIdx = m[1]
		changed = true
	}
	if changed {
		dst.Write(src[lastIdx:])
	}
	return changed
}

func isCodeLikeUnquotedValue(src []byte, start, end int) bool {
	for i := end; i < len(src); i++ {
		switch src[i] {
		case ' ', '\t', '\r', '\n':
			continue
		case '(':
			return true
		default:
			i = len(src)
		}
	}

	value := src[start:end]
	if !bytes.Contains(value, []byte(".")) {
		return false
	}
	for part := range bytes.SplitSeq(value, []byte(".")) {
		if len(part) == 0 || !identifier.IsStartByte(part[0]) {
			return false
		}
		for _, ch := range part[1:] {
			if !identifier.IsContinueByte(ch) {
				return false
			}
		}
	}
	return true
}

func hasSecretTokenBoundaries(src []byte, start, end int) bool {
	return (start == 0 || !isSecretTokenChar(src[start-1])) &&
		(end == len(src) || !isSecretTokenChar(src[end]))
}

func isSecretTokenChar(b byte) bool {
	return b == '_' || b == '-' ||
		(b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9')
}

func MaskSecrets(input string) string {
	if input == "" {
		return ""
	}
	buf := bytes.NewBuffer(make([]byte, 0, len(input)))
	MaskSecretsFast([]byte(input), buf)
	return buf.String()
}
