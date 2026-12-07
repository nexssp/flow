package support

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nexssp/kernel/xerr"
)

// OutputCaptureMaxBytes bounds each captured output stream independently.
// Writers continue accepting bytes after the cap so child processes keep draining.
const OutputCaptureMaxBytes = 1 << 20

// OutputCapture stores at most OutputCaptureMaxBytes while reporting every byte
// as consumed, preventing a verbose child from blocking on a full pipe.
type OutputCapture struct {
	buffer    bytes.Buffer
	truncated bool
}

func (c *OutputCapture) Write(p []byte) (int, error) {
	remaining := OutputCaptureMaxBytes - c.buffer.Len()
	if remaining > 0 {
		if remaining > len(p) {
			remaining = len(p)
		}
		_, _ = c.buffer.Write(p[:remaining])
	}
	if remaining < len(p) {
		c.truncated = true
	}
	return len(p), nil
}

func (c *OutputCapture) String() string { return c.buffer.String() }

func (c *OutputCapture) Len() int { return c.buffer.Len() }

func (c *OutputCapture) Truncated() bool { return c.truncated }

func OutputTruncatedError(kind string, stdout, stderr bool) error {
	streams := make([]string, 0, 2)
	if stdout {
		streams = append(streams, "stdout")
	}
	if stderr {
		streams = append(streams, "stderr")
	}
	return xerr.Internal(fmt.Sprintf("%s output truncated: %s capped at %d bytes each", kind, strings.Join(streams, " and "), OutputCaptureMaxBytes))
}

func InputBytes(input any) []byte {
	switch v := input.(type) {
	case string:
		return []byte(v)
	case []byte:
		return v
	default:
		data, marshalErr := json.Marshal(v)
		if marshalErr != nil {
			return []byte(fmt.Sprint(v))
		}
		return data
	}
}

func DecodeJSON(s string) any {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil
	}
	var out any
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return nil
	}
	return out
}

func ReadStringField(in map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := in[key].(string); ok && value != "" {
			return value
		}
	}
	return ""
}
