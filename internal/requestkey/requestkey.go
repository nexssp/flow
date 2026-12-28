// Package requestkey provides the canonical request fingerprint used by
// shared-state actions such as cache, coalescing, and deduplication.
package requestkey

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// Default hashes a request through canonical JSON. json.Marshal sorts map
// keys, so equal maps produce equal keys. A marshal failure returns "", which
// callers treat as "no key" and bypass shared state rather than caching on an
// arbitrary value.
func Default(request any) string {
	if request == nil {
		return ""
	}
	data, err := json.Marshal(request)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}
