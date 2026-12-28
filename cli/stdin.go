package cli

import (
	"fmt"
	"io"
)

// maxCLIInputBytes caps payloads and formatter input read from stdin. Workflow
// input is a CLI boundary, not a streaming transport; file-backed inputs remain
// available for larger documents.
const maxCLIInputBytes = int64(64 << 20)

func readInputBounded(reader io.Reader, limit int64) (data []byte, exceeded bool, err error) {
	data, err = io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > limit {
		return nil, true, nil
	}
	return data, false, nil
}

func stdinTooLargeError() error {
	return fmt.Errorf("stdin exceeds %d-byte limit", maxCLIInputBytes)
}
