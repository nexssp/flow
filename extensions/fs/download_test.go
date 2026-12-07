package fs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xctx"
	"github.com/nexssp/kernel/xerr"
)

func TestDownloadStreamsAndReportsByteProgress(t *testing.T) {
	const chunkSize = 1 << 20
	body := bytes.Repeat([]byte("x"), 4*chunkSize)
	progressSeen := make(chan struct{})
	var progressOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		if _, err := w.Write(body[:chunkSize]); err != nil {
			return
		}
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("flush response: %v", err)
			return
		}
		select {
		case <-progressSeen:
		case <-time.After(3 * time.Second):
			t.Error("download did not report bytes before the response finished")
			return
		}
		_, _ = w.Write(body[chunkSize:])
	}))
	defer server.Close()

	progressEvents := make(chan xctx.Progress, 128)
	ctx := xctx.WithProgressReporter(t.Context(), func(progress xctx.Progress) {
		progressEvents <- progress
		if progress.Current > 0 {
			progressOnce.Do(func() { close(progressSeen) })
		}
	})
	outputDir := t.TempDir()
	result, err := invokeDownload(ctx, map[string]any{
		"url":            server.URL,
		"path":           "large.bin",
		"output_dir":     outputDir,
		"expected_bytes": int64(len(body)),
	})
	if err != nil {
		t.Fatalf("fs.download returned error: %v", err)
	}
	if result.Files[0].Bytes != int64(len(body)) || result.Files[0].TransferredBytes != int64(len(body)) {
		t.Fatalf("download result = %#v, want %d bytes", result.Files[0], len(body))
	}
	got, err := os.ReadFile(filepath.Join(outputDir, "large.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("downloaded body length = %d, want %d", len(got), len(body))
	}

	var last xctx.Progress
	seenBytes := false
	for len(progressEvents) > 0 {
		progress := <-progressEvents
		if progress.Unit != "bytes" || progress.Metadata["source"] != "fs.download" {
			t.Fatalf("progress event = %#v, want byte progress from fs.download", progress)
		}
		if progress.Current > 0 {
			seenBytes = true
			last = progress
		}
	}
	if !seenBytes || last.Current != int64(len(body)) || last.Total != int64(len(body)) {
		t.Fatalf("final progress = %#v, want %d/%d bytes", last, len(body), len(body))
	}
}

func TestDownloadRevalidatesExistingFileWithETag(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			if got := r.Header.Get("If-None-Match"); got != "" {
				t.Errorf("first If-None-Match = %q, want empty", got)
			}
			w.Header().Set("ETag", `"v1"`)
			_, _ = io.WriteString(w, "stable")
			return
		}
		if got := r.Header.Get("If-None-Match"); got != `"v1"` {
			t.Errorf("second If-None-Match = %q, want %q", got, `"v1"`)
		}
		w.Header().Set("ETag", `"v1"`)
		w.WriteHeader(http.StatusNotModified)
	}))
	defer server.Close()
	outputDir := t.TempDir()
	input := map[string]any{"url": server.URL, "path": "asset.bin", "output_dir": outputDir}

	first, err := invokeDownload(t.Context(), input)
	if err != nil {
		t.Fatalf("initial download failed: %v", err)
	}
	if first.Files[0].Skipped || first.Files[0].TransferredBytes != int64(len("stable")) {
		t.Fatalf("initial result = %#v, want downloaded bytes", first.Files[0])
	}
	second, err := invokeDownload(t.Context(), input)
	if err != nil {
		t.Fatalf("conditional request failed: %v", err)
	}
	if !second.Files[0].Skipped || second.Files[0].Bytes != int64(len("stable")) || second.TransferredBytes != 0 {
		t.Fatalf("revalidated result = %#v, want cached 6-byte file", second)
	}
	if requests.Load() != 2 {
		t.Fatalf("request count = %d, want 2", requests.Load())
	}
	got, err := os.ReadFile(filepath.Join(outputDir, "asset.bin"))
	if err != nil || string(got) != "stable" {
		t.Fatalf("cached file = %q, err = %v; want stable", got, err)
	}
}

func TestDownloadDoesNotTrustMatchingSizeWithoutValidator(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, "new")
	}))
	defer server.Close()
	outputDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(outputDir, "asset.bin"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}

	result, err := invokeDownload(t.Context(), map[string]any{
		"url":            server.URL,
		"path":           "asset.bin",
		"output_dir":     outputDir,
		"expected_bytes": int64(3),
	})
	if err != nil {
		t.Fatalf("download failed: %v", err)
	}
	if result.Files[0].Skipped || requests.Load() != 1 {
		t.Fatalf("result = %#v, requests = %d; want download despite matching size", result.Files[0], requests.Load())
	}
	got, err := os.ReadFile(filepath.Join(outputDir, "asset.bin"))
	if err != nil || string(got) != "new" {
		t.Fatalf("downloaded file = %q, err = %v; want new", got, err)
	}
}

func TestDownloadRefreshesWhenETagChanges(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			w.Header().Set("ETag", `"v1"`)
			_, _ = io.WriteString(w, "old")
			return
		}
		if got := r.Header.Get("If-None-Match"); got != `"v1"` {
			t.Errorf("If-None-Match = %q, want %q", got, `"v1"`)
		}
		w.Header().Set("ETag", `"v2"`)
		_, _ = io.WriteString(w, "new")
	}))
	defer server.Close()
	outputDir := t.TempDir()
	input := map[string]any{"url": server.URL, "path": "asset.bin", "output_dir": outputDir}
	if _, err := invokeDownload(t.Context(), input); err != nil {
		t.Fatalf("initial download failed: %v", err)
	}
	result, err := invokeDownload(t.Context(), input)
	if err != nil {
		t.Fatalf("changed-resource download failed: %v", err)
	}
	if result.Files[0].Skipped || result.Files[0].TransferredBytes != 3 {
		t.Fatalf("changed-resource result = %#v, want newly downloaded 3-byte file", result.Files[0])
	}
	got, err := os.ReadFile(filepath.Join(outputDir, "asset.bin"))
	if err != nil || string(got) != "new" {
		t.Fatalf("downloaded file = %q, err = %v; want new", got, err)
	}
}

func TestDownloadForceBypassesCacheAndPartialFile(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if got := r.Header.Get("If-None-Match"); got != "" {
			t.Errorf("forced If-None-Match = %q, want empty", got)
		}
		if got := r.Header.Get("Range"); got != "" {
			t.Errorf("forced Range = %q, want empty", got)
		}
		w.Header().Set("ETag", `"v2"`)
		_, _ = io.WriteString(w, "fresh")
	}))
	defer server.Close()
	outputDir := t.TempDir()
	input := map[string]any{"url": server.URL, "path": "asset.bin", "output_dir": outputDir}
	if _, err := invokeDownload(t.Context(), input); err != nil {
		t.Fatalf("initial download failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outputDir, "asset.bin.part"), []byte("stale partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	input["force"] = true
	result, err := invokeDownload(t.Context(), input)
	if err != nil {
		t.Fatalf("forced download failed: %v", err)
	}
	if result.Files[0].Skipped || result.Files[0].TransferredBytes != int64(len("fresh")) || requests.Load() != 2 {
		t.Fatalf("forced result = %#v, requests = %d; want a fresh download", result.Files[0], requests.Load())
	}
	got, err := os.ReadFile(filepath.Join(outputDir, "asset.bin"))
	if err != nil || string(got) != "fresh" {
		t.Fatalf("downloaded file = %q, err = %v; want fresh", got, err)
	}
}

func TestDownloadResumesWithRange(t *testing.T) {
	outputDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(outputDir, "model.bin.part"), []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Range"); got != "bytes=3-" {
			t.Errorf("Range header = %q, want bytes=3-", got)
		}
		if got := r.Header.Get("If-Range"); got != `"v1"` {
			t.Errorf("If-Range header = %q, want %q", got, `"v1"`)
		}
		if got := r.Header.Get("If-None-Match"); got != "" {
			t.Errorf("If-None-Match = %q, want empty on a range request", got)
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Range", "bytes 3-9/10")
		w.Header().Set("Content-Length", "7")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, "defghij")
	}))
	defer server.Close()
	writePartialDownloadTestValidator(t, outputDir, "model.bin.part", server.URL, `"v1"`)

	result, err := invokeDownload(t.Context(), map[string]any{
		"url":            server.URL,
		"path":           "model.bin",
		"output_dir":     outputDir,
		"expected_bytes": int64(10),
	})
	if err != nil {
		t.Fatalf("fs.download returned error: %v", err)
	}
	if !result.Files[0].Resumed || result.Files[0].TransferredBytes != 7 || result.Files[0].Bytes != 10 {
		t.Fatalf("download result = %#v, want resumed 7-byte transfer to 10-byte file", result.Files[0])
	}
	got, err := os.ReadFile(filepath.Join(outputDir, "model.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "abcdefghij" {
		t.Fatalf("file contents = %q, want abcdefghij", got)
	}
	if _, err := os.Stat(filepath.Join(outputDir, "model.bin.part")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial file still exists after successful transfer: %v", err)
	}
}

func TestDownloadResumeRestartsWhenIfRangeRepresentationChanges(t *testing.T) {
	outputDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(outputDir, "model.bin.part"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Range") != "bytes=3-" || r.Header.Get("If-Range") != `"v1"` {
			t.Errorf("resume headers = Range %q, If-Range %q", r.Header.Get("Range"), r.Header.Get("If-Range"))
		}
		w.Header().Set("ETag", `"v2"`)
		_, _ = io.WriteString(w, "new-content")
	}))
	defer server.Close()
	writePartialDownloadTestValidator(t, outputDir, "model.bin.part", server.URL, `"v1"`)

	result, err := invokeDownload(t.Context(), map[string]any{
		"url":            server.URL,
		"path":           "model.bin",
		"output_dir":     outputDir,
		"expected_bytes": int64(len("new-content")),
	})
	if err != nil {
		t.Fatalf("fs.download returned error: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(outputDir, "model.bin"))
	if err != nil || string(got) != "new-content" {
		t.Fatalf("downloaded file = %q, err = %v; want only the new representation", got, err)
	}
	if result.Files[0].Resumed || requests.Load() != 1 {
		t.Fatalf("result = %#v, requests = %d; want a full 200 restart", result.Files[0], requests.Load())
	}
}

func TestDownloadRejectsBadStatusRangeAndSize(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		header    string
		body      string
		expected  int64
		partial   string
		wantError string
	}{
		{name: "bad status", status: http.StatusServiceUnavailable, body: "temporarily unavailable", expected: 5, wantError: "HTTP 503"},
		{name: "bad range start", status: http.StatusPartialContent, header: "bytes 2-9/10", body: "12345678", expected: 10, partial: "abc", wantError: "unexpected Content-Range start"},
		{name: "wrong size", status: http.StatusOK, body: "four", expected: 5, wantError: "incomplete transfer"},
		{name: "partial without range", status: http.StatusPartialContent, header: "bytes 0-3/4", body: "four", expected: 4, wantError: "partial content without a Range request"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			outputDir := t.TempDir()
			if tc.partial != "" {
				if err := os.WriteFile(filepath.Join(outputDir, "file.bin.part"), []byte(tc.partial), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.partial != "" {
					w.Header().Set("ETag", `"v1"`)
				}
				if tc.header != "" {
					w.Header().Set("Content-Range", tc.header)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			if tc.partial != "" {
				writePartialDownloadTestValidator(t, outputDir, "file.bin.part", server.URL, `"v1"`)
			}

			_, err := invokeDownload(t.Context(), map[string]any{
				"url":            server.URL,
				"path":           "file.bin",
				"output_dir":     outputDir,
				"expected_bytes": tc.expected,
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("error = %v, want text %q", err, tc.wantError)
			}
		})
	}
}

func TestDownloadCancellationRetainsPartialFile(t *testing.T) {
	const totalSize = 8 << 20
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(totalSize))
		_, _ = w.Write(bytes.Repeat([]byte("c"), 1<<20))
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("flush response: %v", err)
			return
		}
		<-r.Context().Done()
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(t.Context())
	var canceled atomic.Bool
	ctx = xctx.WithProgressReporter(ctx, func(progress xctx.Progress) {
		if progress.Current > 0 && canceled.CompareAndSwap(false, true) {
			cancel()
		}
	})
	outputDir := t.TempDir()
	_, err := invokeDownload(ctx, map[string]any{
		"url":            server.URL,
		"path":           "cancelled.bin",
		"output_dir":     outputDir,
		"expected_bytes": int64(totalSize),
	})
	cancel()
	if err == nil {
		t.Fatal("fs.download succeeded after request cancellation")
	}
	if strings.Contains(err.Error(), "action timed out") {
		t.Fatalf("parent cancellation was reported as an action timeout: %v", err)
	}
	if !canceled.Load() {
		t.Fatal("progress callback did not cancel the request")
	}
	partial, err := os.Stat(filepath.Join(outputDir, "cancelled.bin.part"))
	if err != nil {
		t.Fatalf("partial file was not retained: %v", err)
	}
	if partial.Size() <= 0 || partial.Size() >= totalSize {
		t.Fatalf("partial file size = %d, want between 1 and %d", partial.Size(), totalSize)
	}
}

func TestDownloadOptionDefaultsAndOverrides(t *testing.T) {
	timeout, err := resolveDownloadTimeout("")
	if err != nil || timeout != 30*time.Minute {
		t.Fatalf("default timeout = %s, err = %v; want 30m", timeout, err)
	}
	timeout, err = resolveDownloadTimeout("1h")
	if err != nil || timeout != time.Hour {
		t.Fatalf("overridden timeout = %s, err = %v; want 1h", timeout, err)
	}
	for _, requested := range []string{"0s", "not-a-duration"} {
		if _, err := resolveDownloadTimeout(requested); err == nil {
			t.Errorf("timeout %q was accepted", requested)
		}
	}

	tests := []struct {
		name       string
		requested  int64
		total      int64
		totalKnown bool
		want       int64
		wantError  bool
	}{
		{name: "default", want: defaultDownloadMaxBytes},
		{name: "known total raises default", total: defaultDownloadMaxBytes + 1, totalKnown: true, want: defaultDownloadMaxBytes + 1},
		{name: "unknown total keeps safety cap", total: defaultDownloadMaxBytes + 1, want: defaultDownloadMaxBytes},
		{name: "explicit max overrides known total", requested: 17, total: defaultDownloadMaxBytes + 1, totalKnown: true, want: 17},
		{name: "negative max rejected", requested: -1, wantError: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveDownloadMaxBytes(tc.requested, tc.total, tc.totalKnown)
			if tc.wantError {
				if err == nil {
					t.Fatal("expected invalid max_bytes error")
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("max_bytes = %d, err = %v; want %d", got, err, tc.want)
			}
		})
	}
}

func TestDownloadWorksWithoutTimeoutOrMaxBytes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "payload")
	}))
	defer server.Close()
	outputDir := t.TempDir()
	result, err := invokeDownload(t.Context(), map[string]any{
		"url": server.URL, "path": "file.bin", "output_dir": outputDir,
	})
	if err != nil {
		t.Fatalf("fs.download without optional bounds returned error: %v", err)
	}
	if result.TotalBytes != int64(len("payload")) {
		t.Fatalf("download result = %#v, want 7 bytes", result)
	}
}

func TestDownloadDefaultMaxBytesRaisesForFullySizedManifest(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, "x")
	}))
	defer server.Close()
	_, err := invokeDownload(t.Context(), map[string]any{
		"output_dir": t.TempDir(),
		"files": []map[string]any{
			{"url": server.URL, "path": "first.bin", "expected_bytes": defaultDownloadMaxBytes},
			{"url": server.URL, "path": "second.bin", "expected_bytes": int64(1)},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "incomplete transfer") {
		t.Fatalf("manifest error = %v, want transfer to start under the raised known-size budget", err)
	}
	if requests.Load() != 1 {
		t.Fatalf("request count = %d, want first request after the default budget was raised", requests.Load())
	}
}

func TestDownloadTransportErrorsAreUnavailable(t *testing.T) {
	originalClient := downloadHTTPClient
	downloadHTTPClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("connection refused")
	})}
	defer func() { downloadHTTPClient = originalClient }()

	const url = "https://example.test/assets/file.bin"
	for _, tc := range []struct {
		name   string
		cached bool
	}{
		{name: "main transfer"},
		{name: "cache revalidation", cached: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outputDir := t.TempDir()
			path := "fresh.bin"
			if tc.cached {
				path = "cached.bin"
				target := filepath.Join(outputDir, path)
				body := []byte("cached")
				if err := os.WriteFile(target, body, 0o600); err != nil {
					t.Fatal(err)
				}
				metadata, err := json.Marshal(downloadCacheMetadata{URL: url, ETag: `"v1"`, Bytes: int64(len(body))})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(downloadCachePath(target), metadata, 0o600); err != nil {
					t.Fatal(err)
				}
			}

			_, err := invokeDownload(t.Context(), map[string]any{
				"url": url, "path": path, "output_dir": outputDir,
			})
			if got := xerr.KindFrom(err); got != xerr.KindUnavailable {
				t.Fatalf("download transport error kind = %q, want %q (err = %v)", got, xerr.KindUnavailable, err)
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestDownloadHTTPStatusErrorsHaveResilienceKinds(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   xerr.Kind
	}{
		{status: http.StatusNotFound, want: xerr.KindNotFound},
		{status: http.StatusTooManyRequests, want: xerr.KindTooManyRequests},
		{status: http.StatusGatewayTimeout, want: xerr.KindTimeout},
		{status: http.StatusInternalServerError, want: xerr.KindUnavailable},
		{status: http.StatusNotImplemented, want: xerr.KindUnavailable},
		{status: http.StatusHTTPVersionNotSupported, want: xerr.KindUnavailable},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			if got := xerr.KindFrom(downloadHTTPStatusError(tc.status, "temporary")); got != tc.want {
				t.Fatalf("status %d kind = %q, want %q", tc.status, got, tc.want)
			}
		})
	}
}

func TestDownloadCapsUnknownLengthResponse(t *testing.T) {
	body := strings.Repeat("x", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, body[:16])
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("flush response: %v", err)
			return
		}
		_, _ = io.WriteString(w, body[16:])
	}))
	defer server.Close()

	outputDir := t.TempDir()
	_, err := invokeDownload(t.Context(), map[string]any{
		"url": server.URL, "path": "unknown.bin", "output_dir": outputDir, "max_bytes": int64(32),
	})
	if err == nil || !strings.Contains(err.Error(), "max_bytes") {
		t.Fatalf("unknown-length download error = %v, want max_bytes limit", err)
	}
	partial, err := os.Stat(filepath.Join(outputDir, "unknown.bin.part"))
	if err != nil || partial.Size() != 32 {
		t.Fatalf("partial file = %#v, err = %v; want exactly the 32-byte cap", partial, err)
	}
	if _, err := os.Stat(filepath.Join(outputDir, "unknown.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("oversized target exists: %v", err)
	}
}

func TestDownloadRejectsKnownLengthAboveLimitBeforeWriting(t *testing.T) {
	var requested atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requested.Store(true)
		w.Header().Set("Content-Length", "64")
		_, _ = io.WriteString(w, strings.Repeat("x", 64))
	}))
	defer server.Close()

	outputDir := t.TempDir()
	_, err := invokeDownload(t.Context(), map[string]any{
		"url": server.URL, "path": "large.bin", "output_dir": outputDir, "max_bytes": int64(32),
	})
	if err == nil || !strings.Contains(err.Error(), "max_bytes") {
		t.Fatalf("known-length download error = %v, want max_bytes limit", err)
	}
	if !requested.Load() {
		t.Fatal("server was not contacted")
	}
	if _, err := os.Stat(filepath.Join(outputDir, "large.bin.part")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial file exists despite rejecting the response before streaming: %v", err)
	}
}

func TestDownloadAppliesAggregateManifestBudget(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, "four")
	}))
	defer server.Close()
	outputDir := t.TempDir()
	_, err := invokeDownload(t.Context(), map[string]any{
		"output_dir": outputDir,
		"max_bytes":  int64(7),
		"files": []map[string]any{
			{"url": server.URL, "path": "one.bin", "expected_bytes": int64(4)},
			{"url": server.URL, "path": "two.bin", "expected_bytes": int64(4)},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "exceed max_bytes") {
		t.Fatalf("manifest error = %v, want aggregate byte-limit validation", err)
	}
	if requests.Load() != 0 {
		t.Fatalf("request count = %d, want preflight rejection before HTTP", requests.Load())
	}
}

func TestDownloadTimeoutCancelsStalledResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, "x")
		if err := http.NewResponseController(w).Flush(); err != nil {
			return
		}
		<-r.Context().Done()
	}))
	defer server.Close()

	outputDir := t.TempDir()
	_, err := invokeDownload(t.Context(), map[string]any{
		"url": server.URL, "path": "slow.bin", "output_dir": outputDir,
		"timeout": "200ms", "max_bytes": int64(100),
	})
	if err == nil || !strings.Contains(err.Error(), "action timed out after 200ms") || !strings.Contains(err.Error(), `timeout: "1h"`) {
		t.Fatalf("stalled response error = %v, want actionable 200ms timeout guidance", err)
	}
	if got := xerr.KindFrom(err); got != xerr.KindTimeout {
		t.Fatalf("stalled response kind = %q, want %q", got, xerr.KindTimeout)
	}
	partial, statErr := os.Stat(filepath.Join(outputDir, "slow.bin.part"))
	if statErr != nil || partial.Size() != 1 {
		t.Fatalf("partial file = %#v, err = %v; want the one byte received before timeout", partial, statErr)
	}
}

func TestDownloadRejectsTraversalAndSymlinkPaths(t *testing.T) {
	var requested atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requested.Store(true)
		_, _ = io.WriteString(w, "x")
	}))
	defer server.Close()

	root := t.TempDir()
	_, err := invokeDownload(t.Context(), map[string]any{
		"url":        server.URL,
		"path":       "../escape.bin",
		"output_dir": root,
	})
	if err == nil || !strings.Contains(err.Error(), "invalid file path") {
		t.Fatalf("traversal error = %v, want file-path validation failure", err)
	}
	if requested.Load() {
		t.Fatal("HTTP server was contacted for a traversal path")
	}

	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	_, err = invokeDownload(t.Context(), map[string]any{
		"url":        server.URL,
		"path":       "escape/created.bin",
		"output_dir": root,
	})
	if err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("symlink path error = %v, want symbolic-link rejection", err)
	}
	if requested.Load() {
		t.Fatal("HTTP server was contacted for a symlink path")
	}
	if _, err := os.Stat(filepath.Join(outside, "created.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("outside file exists after rejected path: %v", err)
	}
}

func TestDownloadCannotEscapeWhenParentDirectoryIsReplacedBySymlink(t *testing.T) {
	outputDir := t.TempDir()
	parent := filepath.Join(outputDir, "swap")
	outside := t.TempDir()
	requestReceived := make(chan struct{})
	responseRelease := make(chan struct{})
	var requestOnce sync.Once
	var releaseOnce sync.Once
	releaseResponse := func() { releaseOnce.Do(func() { close(responseRelease) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestOnce.Do(func() { close(requestReceived) })
		<-responseRelease
		_, _ = io.WriteString(w, "payload")
	}))
	defer server.Close()

	done := make(chan struct{})
	var downloadErr error
	downloadCtx, cancelDownload := context.WithCancel(t.Context())
	go func() {
		_, downloadErr = invokeDownload(downloadCtx, map[string]any{
			"url":            server.URL,
			"path":           "swap/payload.bin",
			"output_dir":     outputDir,
			"expected_bytes": int64(len("payload")),
			"force":          true,
		})
		close(done)
	}()
	defer func() {
		cancelDownload()
		releaseResponse()
		<-done
	}()
	select {
	case <-requestReceived:
	case <-time.After(5 * time.Second):
		t.Fatal("HTTP response was not held after download path validation")
	}

	info, err := os.Lstat(parent)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("checked parent = %#v, err = %v; want a real directory", info, err)
	}
	if err := os.Remove(parent); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, parent); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	releaseResponse()

	select {
	case <-done:
		if downloadErr == nil {
			t.Fatal("fs.download succeeded after its checked parent was replaced by an outside symlink")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fs.download did not finish after the HTTP response was released")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("outside directory contains files after rejected download: %v", entries)
	}
}

func TestDownloadReplacesExactTargetSymlink(t *testing.T) {
	const contents = "new"
	var requested atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requested.Store(true)
		_, _ = io.WriteString(w, contents)
	}))
	defer server.Close()

	outputDir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.bin")
	if err := os.WriteFile(outside, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outputDir, "artifact.bin")
	if err := os.Symlink(outside, target); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	result, err := invokeDownload(t.Context(), map[string]any{
		"url":            server.URL,
		"path":           "artifact.bin",
		"output_dir":     outputDir,
		"expected_bytes": int64(len(contents)),
	})
	if err != nil {
		t.Fatalf("fs.download returned error: %v", err)
	}
	if !requested.Load() || len(result.Files) != 1 || result.Files[0].Skipped {
		t.Fatalf("download result = %#v, requested = %t; want a fetched file", result, requested.Load())
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != contents {
		t.Fatalf("downloaded file = %q, want %q", got, contents)
	}
	gotOutside, err := os.ReadFile(outside)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotOutside) != "old" {
		t.Fatalf("outside target changed to %q", gotOutside)
	}
	info, err := os.Lstat(target)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("download target mode = %s, want regular file", info.Mode())
	}
}

func TestDownloadManifestWritesProvenanceReceipt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/config.json":
			_, _ = io.WriteString(w, "{}")
		case "/weights.bin":
			_, _ = io.WriteString(w, "weights")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	outputDir := t.TempDir()

	result, err := invokeDownload(t.Context(), map[string]any{
		"output_dir": outputDir,
		"files": []map[string]any{
			{"url": server.URL + "/config.json", "path": "config.json", "expected_bytes": int64(2)},
			{"url": server.URL + "/weights.bin", "path": "weights.bin", "expected_bytes": int64(7)},
		},
		"receipt_path": ".download-receipt.json",
		"provenance":   map[string]any{"repo_id": "LiquidAI/LFM3-1.7B", "resolved_commit": "abc123"},
	})
	if err != nil {
		t.Fatalf("fs.download returned error: %v", err)
	}
	if len(result.Files) != 2 || result.TotalBytes != 9 || result.TransferredBytes != 9 {
		t.Fatalf("manifest result = %#v", result)
	}
	if result.ReceiptPath == "" {
		t.Fatal("result omitted the receipt path")
	}
	data, err := os.ReadFile(filepath.Join(outputDir, ".download-receipt.json"))
	if err != nil {
		t.Fatal(err)
	}
	var receipt map[string]any
	if err := json.Unmarshal(data, &receipt); err != nil {
		t.Fatalf("decode receipt: %v", err)
	}
	provenance, ok := receipt["provenance"].(map[string]any)
	if !ok || provenance["repo_id"] != "LiquidAI/LFM3-1.7B" || provenance["resolved_commit"] != "abc123" {
		t.Fatalf("receipt provenance = %#v", receipt["provenance"])
	}
}

func invokeDownload(ctx context.Context, input map[string]any) (DownloadResult, error) {
	raw, err := action.InvokeAny(ctx, Download, input)
	if err != nil {
		return DownloadResult{}, err
	}
	result, ok := raw.(DownloadResult)
	if !ok {
		return DownloadResult{}, fmt.Errorf("result type = %T, want fs.DownloadResult", raw)
	}
	return result, nil
}

func writePartialDownloadTestValidator(t *testing.T, dir, partial, url, etag string) {
	t.Helper()
	data, err := json.Marshal(downloadCacheMetadata{URL: url, ETag: etag})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, partial+".validator.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDownloadResumeRequestUsesIfRangeValidator(t *testing.T) {
	cases := []struct {
		name      string
		metadata  *downloadCacheMetadata
		wantRange string
	}{
		{name: "strong ETag", metadata: &downloadCacheMetadata{ETag: `"version-1"`}, wantRange: `"version-1"`},
		{name: "weak ETag falls back to Last-Modified", metadata: &downloadCacheMetadata{ETag: `W/"version-1"`, LastModified: "Sun, 06 Nov 1994 08:49:37 GMT"}, wantRange: "Sun, 06 Nov 1994 08:49:37 GMT"},
		{name: "no validator", metadata: &downloadCacheMetadata{ETag: `W/"version-1"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := newDownloadRequest(t.Context(), DownloadFile{URL: "https://example.test/file"}, 12, tc.metadata)
			if err != nil {
				t.Fatal(err)
			}
			if req.Header.Get("Range") != "bytes=12-" || req.Header.Get("If-Range") != tc.wantRange {
				t.Fatalf("resume headers = %#v, want If-Range %q", req.Header, tc.wantRange)
			}
			if req.Header.Get("If-None-Match") != "" {
				t.Fatalf("resume request unexpectedly sent If-None-Match: %q", req.Header.Get("If-None-Match"))
			}
		})
	}
}

func TestDownloadRedirectPolicyBlocksInternalAndStripsCrossOriginHeaders(t *testing.T) {
	from, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://public.example/a", http.NoBody)
	to, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://8.8.8.8/b", http.NoBody)
	to.Header.Set("X-Api-Key", "secret")
	if err := safeDownloadRedirect(to, []*http.Request{from}); err != nil {
		t.Fatal(err)
	}
	if to.Header.Get("X-Api-Key") != "" {
		t.Fatal("cross-origin custom header was forwarded")
	}
	internal, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://127.0.0.1/private", http.NoBody)
	if err := safeDownloadRedirect(internal, []*http.Request{from}); err == nil {
		t.Fatal("internal redirect was accepted")
	}
}

func TestDownloadResumeRestartsWhen206ValidatorChanges(t *testing.T) {
	outputDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(outputDir, "model.bin.part"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch requests.Add(1) {
		case 1:
			if r.Header.Get("Range") != "bytes=3-" || r.Header.Get("If-Range") != `"v1"` {
				t.Errorf("first request headers = Range %q, If-Range %q", r.Header.Get("Range"), r.Header.Get("If-Range"))
			}
			w.Header().Set("ETag", `"v2"`)
			w.Header().Set("Content-Range", "bytes 3-10/11")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, "changed!")
		case 2:
			if r.Header.Get("Range") != "" || r.Header.Get("If-Range") != "" {
				t.Errorf("fallback request carried resume headers: Range %q, If-Range %q", r.Header.Get("Range"), r.Header.Get("If-Range"))
			}
			w.Header().Set("ETag", `"v2"`)
			_, _ = io.WriteString(w, "new-content")
		default:
			t.Errorf("unexpected request %d", requests.Load())
		}
	}))
	defer server.Close()
	writePartialDownloadTestValidator(t, outputDir, "model.bin.part", server.URL, `"v1"`)

	result, err := invokeDownload(t.Context(), map[string]any{
		"url":            server.URL,
		"path":           "model.bin",
		"output_dir":     outputDir,
		"expected_bytes": int64(len("new-content")),
	})
	if err != nil {
		t.Fatalf("fs.download returned error: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(outputDir, "model.bin"))
	if err != nil || string(got) != "new-content" {
		t.Fatalf("downloaded file = %q, err = %v; want only the new representation", got, err)
	}
	if result.Files[0].Resumed || requests.Load() != 2 {
		t.Fatalf("result = %#v, requests = %d; want a full fallback after the mismatched 206", result.Files[0], requests.Load())
	}
}
