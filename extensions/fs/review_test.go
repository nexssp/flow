package fs

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadOperatorHonorsConfiguredMaxBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "value.txt")
	if err := os.WriteFile(path, []byte("123456"), 0o600); err != nil {
		t.Fatal(err)
	}
	var configErr error
	for _, err := range Read(ReadConfig{MaxBytes: -1})(nil) {
		configErr = err
	}
	if configErr == nil {
		t.Fatal("negative fs.read max_bytes was accepted")
	}
	roots := &readRootCache{}
	defer func() { _ = roots.Close() }()
	if _, err := readFileContentAtWithRoots(path, "", nil, make([]byte, readBufferSize), 5, roots); err == nil ||
		!strings.Contains(err.Error(), "5-byte limit") {
		t.Fatalf("fs.read max_bytes error = %v, want 5-byte limit", err)
	}
	if roots.root == nil || roots.key == "" {
		t.Fatal("fs.read did not retain its rooted directory handle")
	}
}

func TestDownloadHTTPClientDefinesPhaseTimeouts(t *testing.T) {
	transport, ok := downloadHTTPClient.Transport.(*http.Transport)
	if !ok || transport == nil {
		t.Fatalf("download client transport = %T, want *http.Transport", downloadHTTPClient.Transport)
	}
	if transport.TLSHandshakeTimeout <= 0 || transport.ResponseHeaderTimeout <= 0 {
		t.Fatalf("download transport timeouts = tls %s, headers %s; want positive bounds",
			transport.TLSHandshakeTimeout, transport.ResponseHeaderTimeout)
	}
}
