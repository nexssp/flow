package fs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xctx"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xfs"

	flowfiles "github.com/nexssp/flow/extensions/files"
)

// DownloadFile is one HTTP resource in a generic download manifest. Path is
// a slash-separated relative path below DownloadRequest.OutputDir.
type DownloadFile struct {
	URL           string            `json:"url"`
	Path          string            `json:"path"`
	ExpectedBytes int64             `json:"expected_bytes,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
}

// DownloadRequest downloads one URL or a manifest of URLs without buffering
// response bodies in memory. A .part file is retained on transfer failure and is
// resumed with HTTP Range on the next run. Timeout defaults to 30 minutes and
// MaxBytes defaults to 10 GiB for the combined final size of all files in this
// invocation.
type DownloadRequest struct {
	Timeout       string            `json:"timeout,omitempty"`
	MaxBytes      int64             `json:"max_bytes,omitempty"`
	URL           string            `json:"url,omitempty"`
	Path          string            `json:"path,omitempty"`
	ExpectedBytes int64             `json:"expected_bytes,omitempty"`
	Force         bool              `json:"force,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
	OutputDir     string            `json:"output_dir,omitempty"`
	Files         []DownloadFile    `json:"files,omitempty"`
	ReceiptPath   string            `json:"receipt_path,omitempty"`
	Provenance    map[string]any    `json:"provenance,omitempty"`
}

// DownloadFileResult describes the verified final file. TransferredBytes is
// only bytes received during this invocation; Bytes is the complete file size.
type DownloadFileResult struct {
	Path             string `json:"path"`
	Bytes            int64  `json:"bytes"`
	TransferredBytes int64  `json:"transferred_bytes"`
	Resumed          bool   `json:"resumed"`
	Skipped          bool   `json:"skipped,omitempty"`
}

// DownloadResult summarizes one action invocation and is also the payload
// stored in the optional receipt (with caller-supplied provenance).
type DownloadResult struct {
	Files            []DownloadFileResult `json:"files"`
	TotalBytes       int64                `json:"total_bytes"`
	TransferredBytes int64                `json:"transferred_bytes"`
	ReceiptPath      string               `json:"receipt_path,omitempty"`
}

const (
	downloadDialTimeout           = 30 * time.Second
	downloadTLSHandshakeTimeout   = 15 * time.Second
	downloadResponseHeaderTimeout = 60 * time.Second
)

var downloadHTTPClient = &http.Client{
	CheckRedirect: safeDownloadRedirect,
	Transport:     newDownloadHTTPTransport(),
}

func newDownloadHTTPTransport() *http.Transport {
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		transport = &http.Transport{}
	} else {
		transport = transport.Clone()
	}
	transport.DialContext = (&net.Dialer{
		Timeout:   downloadDialTimeout,
		KeepAlive: 30 * time.Second,
	}).DialContext
	transport.TLSHandshakeTimeout = downloadTLSHandshakeTimeout
	transport.ResponseHeaderTimeout = downloadResponseHeaderTimeout
	return transport
}

//nolint:gosec // G119: cross-origin redirects clear all headers before following and internal destinations are blocked.
func safeDownloadRedirect(req *http.Request, via []*http.Request) error {
	if len(via) == 0 {
		return errors.New("redirect without an originating request")
	}
	if len(via) >= 10 {
		return errors.New("too many redirects")
	}
	prev := via[len(via)-1].URL
	sameOrigin := strings.EqualFold(prev.Scheme, req.URL.Scheme) && strings.EqualFold(prev.Host, req.URL.Host)
	if !sameOrigin {
		req.Header = make(http.Header)
		if downloadRedirectHostIsInternal(req.Context(), req.URL.Hostname()) {
			return fmt.Errorf("redirect to internal address %q is blocked", req.URL.Host)
		}
	}
	return nil
}

func downloadRedirectHostIsInternal(ctx context.Context, host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()
	}
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(addresses) == 0 {
		return true
	}
	for _, address := range addresses {
		ip := address.IP
		if ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			return true
		}
	}
	return false
}

const downloadProgressInterval int64 = 1 << 20

const (
	defaultDownloadTimeout  = 30 * time.Minute
	defaultDownloadMaxBytes = int64(10 << 30)
)

var errDownloadActionTimeout = errors.New("fs.download action timeout")

// Download streams HTTP bodies to disk, reporting real byte progress through
// Kernel's supported xctx.ReportProgress API. It accepts either url/path fields
// for one file or a files array for a generic manifest.
var Download = action.New[DownloadRequest, DownloadResult]("fs.download", downloadHTTP).
	Description("Stream HTTP downloads with byte progress, resumable Range requests, conditional cache validation, and defaulted timeout and aggregate byte limits").
	Tag("fs", "network").
	Build()

func downloadHTTP(ctx context.Context, req DownloadRequest) (result DownloadResult, retErr error) {
	defer func() {
		if retErr != nil {
			retErr = xerr.From(retErr)
		}
	}()
	if err := ctx.Err(); err != nil {
		return DownloadResult{}, err
	}
	timeout, err := resolveDownloadTimeout(req.Timeout)
	if err != nil {
		return DownloadResult{}, err
	}
	actionCtx, cancel := context.WithTimeoutCause(ctx, timeout, errDownloadActionTimeout)
	defer cancel()
	ctx = actionCtx
	defer func() {
		if retErr != nil && errors.Is(context.Cause(actionCtx), errDownloadActionTimeout) {
			retErr = xerr.Timeout(fmt.Sprintf("fs.download: action timed out after %s; change timeout in this fs.download call, for example: timeout: \"1h\"", timeout))
		}
	}()
	if req.OutputDir == "" {
		req.OutputDir = "."
	}
	files, err := normalizeDownloadFiles(req)
	if err != nil {
		return DownloadResult{}, err
	}
	total, totalKnown, err := expectedDownloadBytes(files)
	if err != nil {
		return DownloadResult{}, err
	}
	maxBytes, err := resolveDownloadMaxBytes(req.MaxBytes, total, totalKnown)
	if err != nil {
		return DownloadResult{}, err
	}
	if total > maxBytes {
		return DownloadResult{}, xerr.Validation(fmt.Sprintf("fs.download: known expected bytes %d exceed max_bytes %d", total, maxBytes))
	}
	rootPath, err := resolveDownloadRoot(req.OutputDir)
	if err != nil {
		return DownloadResult{}, xerr.Internal("fs.download: prepare output directory", err)
	}
	root, err := xfs.OpenRoot(rootPath)
	if err != nil {
		return DownloadResult{}, xerr.Internal("fs.download: open output root", err)
	}
	defer func() {
		if closeErr := root.Close(); closeErr != nil {
			retErr = errors.Join(retErr, xerr.Internal("fs.download: close output root", closeErr))
		}
	}()
	progressTotal := total
	if !totalKnown {
		progressTotal = 0
	}
	result, err = downloadFiles(ctx, files, root, rootPath, total, progressTotal, req.Force, maxBytes)
	if err != nil {
		return result, err
	}

	if req.ReceiptPath != "" {
		receiptTarget, err := safeDownloadTarget(root, rootPath, req.ReceiptPath)
		if err != nil {
			return result, xerr.Validation("fs.download receipt: " + err.Error())
		}
		if err := writeDownloadReceipt(root, receiptTarget.relative, result, req.Provenance); err != nil {
			return result, xerr.Internal("fs.download: write receipt", err)
		}
		result.ReceiptPath = receiptTarget.path
	}
	reportDownloadProgress(ctx, result.TotalBytes, result.TotalBytes, "HTTP download manifest complete", "")
	return result, nil
}

func normalizeDownloadFiles(req DownloadRequest) ([]DownloadFile, error) {
	files := req.Files
	if len(files) == 0 {
		if req.URL == "" || req.Path == "" {
			return nil, xerr.BadRequest("fs.download: provide url and path, or a non-empty files manifest")
		}
		files = []DownloadFile{{URL: req.URL, Path: req.Path, ExpectedBytes: req.ExpectedBytes, Headers: req.Headers}}
	}
	for i, file := range files {
		if file.URL == "" || file.Path == "" {
			return nil, xerr.BadRequest(fmt.Sprintf("fs.download: files[%d] requires url and path", i))
		}
		if file.ExpectedBytes < 0 {
			return nil, xerr.Validation(fmt.Sprintf("fs.download: files[%d] expected_bytes cannot be negative", i))
		}
		if err := validateDownloadURL(file.URL); err != nil {
			return nil, xerr.Validation(fmt.Sprintf("fs.download: files[%d]: %v", i, err))
		}
		if _, err := validateRelativeDownloadPath(file.Path); err != nil {
			return nil, xerr.Validation(fmt.Sprintf("fs.download: files[%d]: %v", i, err))
		}
	}
	return files, nil
}

func expectedDownloadBytes(files []DownloadFile) (total int64, totalKnown bool, err error) {
	totalKnown = true
	for _, file := range files {
		if file.ExpectedBytes == 0 {
			totalKnown = false
			continue
		}
		if file.ExpectedBytes > int64(^uint64(0)>>1)-total {
			return 0, false, xerr.Validation("fs.download: total expected byte count overflows int64")
		}
		total += file.ExpectedBytes
	}
	return total, totalKnown, nil
}

func resolveDownloadTimeout(requested string) (time.Duration, error) {
	if requested == "" {
		return defaultDownloadTimeout, nil
	}
	timeout, err := time.ParseDuration(requested)
	if err != nil || timeout <= 0 {
		return 0, xerr.Validation("fs.download: timeout must be a positive Go duration such as 30m or 2h")
	}
	return timeout, nil
}

func resolveDownloadMaxBytes(requested, total int64, totalKnown bool) (int64, error) {
	if requested < 0 {
		return 0, xerr.Validation("fs.download: max_bytes must be a positive int64 byte limit")
	}
	if requested > 0 {
		return requested, nil
	}
	maxBytes := defaultDownloadMaxBytes
	if totalKnown && total > maxBytes {
		maxBytes = total
	}
	return maxBytes, nil
}

func downloadFiles(ctx context.Context, files []DownloadFile, root *xfs.Root, rootPath string, total, progressTotal int64, force bool, maxBytes int64) (DownloadResult, error) {
	result := DownloadResult{Files: make([]DownloadFileResult, 0, len(files)), TotalBytes: total}
	var completedBefore int64
	reportDownloadProgress(ctx, 0, progressTotal, "Starting HTTP download manifest", "")
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		remainingBytes := maxBytes - completedBefore
		if remainingBytes <= 0 || (file.ExpectedBytes > 0 && file.ExpectedBytes > remainingBytes) {
			return result, xerr.Validation(fmt.Sprintf("fs.download: file %q exceeds remaining max_bytes budget of %d", file.Path, remainingBytes))
		}
		target, err := safeDownloadTarget(root, rootPath, file.Path)
		if err != nil {
			return result, xerr.Validation("fs.download: " + err.Error())
		}
		fileResult, err := downloadOne(ctx, file, root, target, completedBefore, progressTotal, force, remainingBytes)
		if err != nil {
			return result, fmt.Errorf("fs.download: %s: %w", file.Path, err)
		}
		result.Files = append(result.Files, fileResult)
		result.TransferredBytes += fileResult.TransferredBytes
		completedBefore += fileResult.Bytes
	}
	result.TotalBytes = completedBefore
	return result, nil
}

func validateDownloadURL(raw string) error {
	parsed, err := url.ParseRequestURI(raw)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
		return errors.New("URL must be an http or https URL without embedded credentials")
	}
	return nil
}

func validateRelativeDownloadPath(name string) (string, error) {
	if err := flowfiles.ValidatePath(name); err != nil {
		return "", err
	}
	rel := filepath.FromSlash(name)
	if !filepath.IsLocal(rel) {
		return "", fmt.Errorf("unsafe relative path %q", name)
	}
	return rel, nil
}

func resolveDownloadRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

type downloadTarget struct {
	relative string
	path     string
}

func safeDownloadTarget(root *xfs.Root, rootPath, relative string) (downloadTarget, error) {
	rel, err := validateRelativeDownloadPath(relative)
	if err != nil {
		return downloadTarget{}, err
	}
	components := strings.Split(rel, string(os.PathSeparator))
	parent := ""
	for _, component := range components[:len(components)-1] {
		parent = filepath.Join(parent, component)
		info, err := root.Lstat(parent)
		if errors.Is(err, os.ErrNotExist) {
			if mkdirErr := root.Mkdir(parent, 0o755); mkdirErr != nil && !errors.Is(mkdirErr, os.ErrExist) {
				return downloadTarget{}, fmt.Errorf("create parent directory: %w", mkdirErr)
			}
			info, err = root.Lstat(parent)
		}
		if err != nil {
			return downloadTarget{}, fmt.Errorf("inspect parent directory: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return downloadTarget{}, fmt.Errorf("path %q crosses a symbolic link", relative)
		}
		if !info.IsDir() {
			return downloadTarget{}, fmt.Errorf("parent component %q is not a directory", component)
		}
	}
	return downloadTarget{relative: rel, path: filepath.Join(rootPath, rel)}, nil
}

func downloadOne(ctx context.Context, file DownloadFile, root *xfs.Root, target downloadTarget, completedBefore, total int64, force bool, maxBytes int64) (DownloadFileResult, error) {
	partial := target.relative + ".part"
	if force {
		if err := discardPartialDownload(root, partial); err != nil {
			return DownloadFileResult{Path: target.path}, err
		}
	} else {
		cachedResult, handled, err := tryCachedDownload(ctx, file, root, target, partial, completedBefore, total, maxBytes)
		if err != nil || handled {
			return cachedResult, err
		}
	}
	return downloadUncached(ctx, file, root, target, partial, completedBefore, total, maxBytes)
}

func tryCachedDownload(ctx context.Context, file DownloadFile, root *xfs.Root, target downloadTarget, partial string, completedBefore, total, maxBytes int64) (DownloadFileResult, bool, error) {
	cached := readDownloadCache(root, file, target.relative)
	if cached == nil {
		return DownloadFileResult{}, false, nil
	}
	if cached.Bytes > maxBytes {
		return DownloadFileResult{Path: target.path}, true, fmt.Errorf("cached file size %d exceeds remaining max_bytes budget %d", cached.Bytes, maxBytes)
	}
	request, err := newDownloadRequest(ctx, file, 0, cached)
	if err != nil {
		return DownloadFileResult{Path: target.path}, true, err
	}
	response, err := downloadHTTPClient.Do(request)
	if err != nil {
		return DownloadFileResult{Path: target.path}, true, fmt.Errorf("request failed: %w", xerr.MapTransportError(err))
	}
	if response.StatusCode != http.StatusNotModified {
		defer response.Body.Close()
		result, streamErr := streamAndCacheDownload(ctx, response, root, file, target, partial, 0, completedBefore, total, maxBytes)
		return result, true, streamErr
	}
	_ = response.Body.Close()
	if result, ok := cachedDownloadResult(root, file, target, *cached); ok {
		reportDownloadProgress(ctx, completedBefore+result.Bytes, total, "Cache validated: "+file.Path, file.Path)
		return result, true, nil
	}
	// The server confirms its representation is unchanged, but the local
	// file no longer matches the saved metadata. Fetch it unconditionally.
	if err := discardPartialDownload(root, partial); err != nil {
		return DownloadFileResult{Path: target.path}, true, err
	}
	return DownloadFileResult{}, false, nil
}

func downloadUncached(ctx context.Context, file DownloadFile, root *xfs.Root, target downloadTarget, partial string, completedBefore, total, maxBytes int64) (DownloadFileResult, error) {
	result, offset, recovered, err := preparePartialDownload(root, file, target, partial)
	if err != nil {
		return result, err
	}
	if recovered {
		if result.Bytes > maxBytes {
			return result, fmt.Errorf("recovered file size %d exceeds remaining max_bytes budget %d", result.Bytes, maxBytes)
		}
		reportDownloadProgress(ctx, completedBefore+result.Bytes, total, "Recovered complete temporary file: "+file.Path, file.Path)
		return result, nil
	}
	if offset >= maxBytes {
		return result, fmt.Errorf("partial file already uses the remaining max_bytes budget of %d", maxBytes)
	}
	resumeMeta, offset, err := prepareResume(root, file, partial, offset)
	if err != nil {
		return result, err
	}
	return requestAndStreamDownload(ctx, file, root, target, partial, offset, resumeMeta, completedBefore, total, maxBytes)
}

func prepareResume(root *xfs.Root, file DownloadFile, partial string, offset int64) (*downloadCacheMetadata, int64, error) {
	if offset == 0 {
		return nil, 0, nil
	}
	metadata := readPartialDownloadValidator(root, file, partial)
	if metadata != nil {
		return metadata, offset, nil
	}
	if err := discardPartialDownload(root, partial); err != nil {
		return nil, 0, err
	}
	return nil, 0, nil
}

func requestAndStreamDownload(ctx context.Context, file DownloadFile, root *xfs.Root, target downloadTarget, partial string, offset int64, resumeMeta *downloadCacheMetadata, completedBefore, total, maxBytes int64) (DownloadFileResult, error) {
	result := DownloadFileResult{Path: target.path}
	request, err := newDownloadRequest(ctx, file, offset, resumeMeta)
	if err != nil {
		return result, err
	}
	response, err := downloadHTTPClient.Do(request)
	if err != nil {
		return result, fmt.Errorf("request failed: %w", xerr.MapTransportError(err))
	}
	if offset > 0 && response.StatusCode == http.StatusPartialContent && !downloadResponseMatchesIfRange(response, request) {
		_ = response.Body.Close()
		if discardErr := discardPartialDownload(root, partial); discardErr != nil {
			return result, discardErr
		}
		offset = 0
		request, err = newDownloadRequest(ctx, file, 0, nil)
		if err != nil {
			return result, err
		}
		response, err = downloadHTTPClient.Do(request)
		if err != nil {
			return result, fmt.Errorf("request failed after resume validation: %w", xerr.MapTransportError(err))
		}
	}
	if offset > 0 && response.StatusCode == http.StatusOK {
		if err := discardPartialDownload(root, partial); err != nil {
			_ = response.Body.Close()
			return result, err
		}
		offset = 0
	}
	defer response.Body.Close()
	return streamAndCacheDownload(ctx, response, root, file, target, partial, offset, completedBefore, total, maxBytes)
}

type downloadCacheMetadata struct {
	ETag         string `json:"etag,omitempty"`
	LastModified string `json:"last_modified,omitempty"`
	URL          string `json:"url"`
	Bytes        int64  `json:"bytes"`
}

func downloadCachePath(target string) string {
	return target + ".http-cache.json"
}

func readDownloadCache(root *xfs.Root, file DownloadFile, target string) *downloadCacheMetadata {
	if len(file.Headers) > 0 {
		return nil
	}
	targetInfo, err := root.Lstat(target)
	if err != nil || !targetInfo.Mode().IsRegular() {
		return nil
	}
	cachePath := downloadCachePath(target)
	cacheInfo, err := root.Lstat(cachePath)
	if err != nil || !cacheInfo.Mode().IsRegular() {
		return nil
	}
	data, err := root.ReadFile(cachePath)
	if err != nil {
		return nil
	}
	var metadata downloadCacheMetadata
	if err := json.Unmarshal(data, &metadata); err != nil {
		return nil
	}
	if metadata.URL != file.URL || metadata.Bytes != targetInfo.Size() || metadata.Bytes < 0 ||
		(file.ExpectedBytes > 0 && metadata.Bytes != file.ExpectedBytes) ||
		(metadata.ETag == "" && metadata.LastModified == "") {
		return nil
	}
	return &metadata
}

func cachedDownloadResult(root *xfs.Root, file DownloadFile, target downloadTarget, previous downloadCacheMetadata) (DownloadFileResult, bool) {
	current := readDownloadCache(root, file, target.relative)
	if current == nil || *current != previous {
		return DownloadFileResult{Path: target.path}, false
	}
	return DownloadFileResult{Path: target.path, Bytes: current.Bytes, Skipped: true}, true
}

func readPartialDownloadValidator(root *xfs.Root, file DownloadFile, partial string) *downloadCacheMetadata {
	path := partial + ".validator.json"
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return nil
	}
	data, err := root.ReadFile(path)
	if err != nil {
		return nil
	}
	var metadata downloadCacheMetadata
	if json.Unmarshal(data, &metadata) != nil || metadata.URL != file.URL || (metadata.ETag == "" && metadata.LastModified == "") {
		return nil
	}
	if strings.HasPrefix(metadata.ETag, "W/") && metadata.LastModified == "" {
		return nil
	}
	return &metadata
}

func discardPartialDownload(root *xfs.Root, partial string) error {
	info, err := root.Lstat(partial)
	if errors.Is(err, os.ErrNotExist) {
		return removePartialDownloadValidator(root, partial)
	}
	if err != nil {
		return fmt.Errorf("inspect temporary file: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("temporary path %q is not a regular file", partial)
	}
	if err := root.Remove(partial); err != nil {
		return fmt.Errorf("remove temporary file for forced download: %w", err)
	}
	return removePartialDownloadValidator(root, partial)
}

func removePartialDownloadValidator(root *xfs.Root, partial string) error {
	if err := root.Remove(partial + ".validator.json"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove temporary validator: %w", err)
	}
	return nil
}

func preparePartialDownload(root *xfs.Root, file DownloadFile, target downloadTarget, partial string) (result DownloadFileResult, offset int64, recovered bool, err error) {
	result = DownloadFileResult{Path: target.path}
	partialInfo, err := root.Lstat(partial)
	if err == nil {
		if partialInfo.Mode()&os.ModeSymlink != 0 || !partialInfo.Mode().IsRegular() {
			return result, 0, false, fmt.Errorf("temporary path %q is not a regular file", partial)
		}
		if file.ExpectedBytes > 0 && partialInfo.Size() >= file.ExpectedBytes {
			if partialInfo.Size() == file.ExpectedBytes {
				if renameErr := root.Rename(partial, target.relative); renameErr != nil {
					return result, 0, false, fmt.Errorf("commit complete temporary file: %w", renameErr)
				}
				result.Bytes = partialInfo.Size()
				result.Resumed = true
				return result, 0, true, nil
			}
			if removeErr := root.Remove(partial); removeErr != nil {
				return result, 0, false, fmt.Errorf("remove oversized temporary file: %w", removeErr)
			}
		} else if partialInfo.Size() > 0 {
			return result, partialInfo.Size(), false, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return result, 0, false, fmt.Errorf("inspect temporary file: %w", err)
	}
	return result, 0, false, nil
}

func newDownloadRequest(ctx context.Context, file DownloadFile, offset int64, cached *downloadCacheMetadata) (*http.Request, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, file.URL, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	for key, value := range file.Headers {
		request.Header.Set(key, value)
	}
	if offset > 0 {
		request.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
		if cached != nil {
			if cached.ETag != "" && !strings.HasPrefix(cached.ETag, "W/") {
				request.Header.Set("If-Range", cached.ETag)
			} else if cached.LastModified != "" {
				request.Header.Set("If-Range", cached.LastModified)
			}
		}
	} else if cached != nil {
		if cached.ETag != "" {
			request.Header.Set("If-None-Match", cached.ETag)
		}
		if cached.LastModified != "" {
			request.Header.Set("If-Modified-Since", cached.LastModified)
		}
	}
	return request, nil
}

func downloadResponseMatchesIfRange(response *http.Response, request *http.Request) bool {
	validator := request.Header.Get("If-Range")
	if validator == "" {
		return false
	}
	if strings.HasPrefix(validator, "\"") {
		return response.Header.Get("ETag") == validator
	}
	return response.Header.Get("Last-Modified") == validator
}

func writePartialDownloadValidator(root *xfs.Root, file DownloadFile, partial string, headers http.Header) error {
	path := partial + ".validator.json"
	metadata := downloadCacheMetadata{
		URL:          file.URL,
		ETag:         strings.TrimSpace(headers.Get("ETag")),
		LastModified: strings.TrimSpace(headers.Get("Last-Modified")),
	}
	if metadata.ETag == "" && metadata.LastModified == "" {
		if err := root.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	return root.WriteFileAtomic(path, append(data, '\n'), 0o600)
}

func streamAndCacheDownload(ctx context.Context, response *http.Response, root *xfs.Root, file DownloadFile, target downloadTarget, partial string, offset, completedBefore, total, maxBytes int64) (DownloadFileResult, error) {
	result := DownloadFileResult{Path: target.path}
	details, err := inspectDownloadResponse(response, file, offset, maxBytes)
	if err != nil {
		return result, err
	}
	if validatorErr := writePartialDownloadValidator(root, file, partial, response.Header); validatorErr != nil {
		return result, fmt.Errorf("save partial-download validator: %w", validatorErr)
	}
	result, err = streamDownloadResponse(ctx, response, root, file, target, partial, details, completedBefore, total, maxBytes)
	if err != nil {
		return result, err
	}
	if err := writeDownloadCache(root, file, target.relative, response.Header, result.Bytes); err != nil {
		return result, fmt.Errorf("save HTTP cache metadata: %w", err)
	}
	return result, nil
}

func writeDownloadCache(root *xfs.Root, file DownloadFile, target string, headers http.Header, bytes int64) error {
	cachePath := downloadCachePath(target)
	removeCache := func() error {
		if err := root.Remove(cachePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if len(file.Headers) > 0 || strings.TrimSpace(headers.Get("Vary")) == "*" {
		return removeCache()
	}
	metadata := downloadCacheMetadata{
		URL:          file.URL,
		ETag:         strings.TrimSpace(headers.Get("ETag")),
		LastModified: strings.TrimSpace(headers.Get("Last-Modified")),
		Bytes:        bytes,
	}
	if metadata.ETag == "" && metadata.LastModified == "" {
		return removeCache()
	}
	data, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	return root.WriteFileAtomic(cachePath, append(data, '\n'), 0o600)
}

type downloadResponseDetails struct {
	offset        int64
	bodyBytes     int64
	expectedTotal int64
}

func inspectDownloadResponse(response *http.Response, file DownloadFile, offset, maxBytes int64) (downloadResponseDetails, error) {
	details := downloadResponseDetails{offset: offset, bodyBytes: response.ContentLength, expectedTotal: file.ExpectedBytes}
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
		body, err := io.ReadAll(io.LimitReader(response.Body, 4096))
		if err != nil {
			return details, xerr.MapTransportError(err)
		}
		return details, downloadHTTPStatusError(response.StatusCode, strings.TrimSpace(string(body)))
	}
	if response.StatusCode == http.StatusPartialContent {
		if offset == 0 {
			return details, errors.New("server returned partial content without a Range request")
		}
		bodyBytes, declaredTotal, err := validateDownloadContentRange(response.Header.Get("Content-Range"), offset, file.ExpectedBytes)
		if err != nil {
			return details, err
		}
		details.bodyBytes = bodyBytes
		if declaredTotal >= 0 {
			details.expectedTotal = declaredTotal
		}
	} else {
		// A server may ignore Range and return the complete representation. In
		// that case restart from byte zero rather than append duplicate content.
		details.offset = 0
	}
	if response.ContentLength >= 0 && details.bodyBytes >= 0 && response.ContentLength != details.bodyBytes {
		return details, fmt.Errorf("response Content-Length %d does not match range body length %d", response.ContentLength, details.bodyBytes)
	}
	if details.expectedTotal == 0 && response.StatusCode == http.StatusOK && response.ContentLength >= 0 {
		details.expectedTotal = response.ContentLength
	}
	if details.offset > maxBytes {
		return details, fmt.Errorf("resume offset %d exceeds max_bytes budget %d", details.offset, maxBytes)
	}
	if details.expectedTotal > maxBytes {
		return details, fmt.Errorf("expected file size %d exceeds max_bytes budget %d", details.expectedTotal, maxBytes)
	}
	if details.bodyBytes >= 0 && details.bodyBytes > maxBytes-details.offset {
		return details, fmt.Errorf("response body size %d exceeds remaining max_bytes budget %d", details.bodyBytes, maxBytes-details.offset)
	}
	return details, nil
}

func downloadHTTPStatusError(status int, body string) error {
	message := fmt.Sprintf("fs.download: HTTP %d: %s", status, body)
	switch status {
	case http.StatusUnauthorized:
		return xerr.Unauthorized(message)
	case http.StatusForbidden:
		return xerr.Forbidden(message)
	case http.StatusNotFound:
		return xerr.NotFound(message)
	case http.StatusMethodNotAllowed:
		return xerr.MethodNotAllowed(message)
	case http.StatusConflict:
		return xerr.Conflict(message)
	case http.StatusTooManyRequests:
		return xerr.TooManyRequests(message)
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return xerr.Timeout(message)
	case http.StatusBadGateway, http.StatusServiceUnavailable:
		return xerr.Unavailable(message)
	default:
		if status >= 500 && status < 600 {
			return xerr.Unavailable(message)
		}
		return xerr.BadRequest(message)
	}
}

func validateDownloadContentRange(header string, offset, expectedTotal int64) (bodyBytes, declaredTotal int64, err error) {
	start, end, rangeTotal, parseErr := parseContentRange(header)
	if parseErr != nil {
		return 0, 0, parseErr
	}
	if start != offset {
		return 0, 0, fmt.Errorf("unexpected Content-Range start %d for resume offset %d", start, offset)
	}
	if rangeTotal >= 0 && expectedTotal > 0 && rangeTotal != expectedTotal {
		return 0, 0, fmt.Errorf("Content-Range total %d does not match expected size %d", rangeTotal, expectedTotal)
	}
	return end - start + 1, rangeTotal, nil
}

func streamDownloadResponse(ctx context.Context, response *http.Response, root *xfs.Root, file DownloadFile, target downloadTarget, partial string, details downloadResponseDetails, completedBefore, total, maxBytes int64) (DownloadFileResult, error) {
	result := DownloadFileResult{Path: target.path}
	flags := os.O_CREATE | os.O_WRONLY
	if details.offset > 0 {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	out, err := root.OpenFile(partial, flags, 0o644)
	if err != nil {
		return result, fmt.Errorf("open temporary output: %w", err)
	}
	progress := &downloadProgressReader{
		reader: response.Body, ctx: ctx, filename: file.Path,
		completedBefore: completedBefore, initialBytes: details.offset,
		fileExpected: details.expectedTotal, total: total,
	}
	written, copyErr := copyDownloadBody(out, progress, details, maxBytes)
	closeErr := out.Close()
	if copyErr != nil {
		return result, fmt.Errorf("stream response body: %w", copyErr)
	}
	if closeErr != nil {
		return result, fmt.Errorf("close temporary output: %w", closeErr)
	}
	if details.bodyBytes >= 0 && written != details.bodyBytes {
		return result, fmt.Errorf("incomplete range response: received %d bytes, expected %d (partial file retained)", written, details.bodyBytes)
	}
	finalBytes := details.offset + written
	if details.expectedTotal > 0 && finalBytes != details.expectedTotal {
		return result, fmt.Errorf("incomplete transfer: received %d of %d bytes (partial file retained)", finalBytes, details.expectedTotal)
	}
	if err := root.Rename(partial, target.relative); err != nil {
		return result, fmt.Errorf("commit downloaded file: %w", err)
	}
	if err := root.Remove(partial + ".validator.json"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return result, fmt.Errorf("remove temporary validator after commit: %w", err)
	}
	result.Bytes = finalBytes
	result.TransferredBytes = written
	result.Resumed = details.offset > 0
	reportDownloadProgress(ctx, completedBefore+finalBytes, total, "Downloaded: "+file.Path, file.Path)
	return result, nil
}

func copyDownloadBody(out io.Writer, progress *downloadProgressReader, details downloadResponseDetails, maxBytes int64) (int64, error) {
	copyLimit := maxBytes - details.offset
	if details.bodyBytes >= 0 && details.bodyBytes < copyLimit {
		copyLimit = details.bodyBytes
	}
	if details.expectedTotal > 0 && details.expectedTotal-details.offset < copyLimit {
		copyLimit = details.expectedTotal - details.offset
	}
	written, err := io.Copy(out, io.LimitReader(progress, copyLimit))
	if err != nil {
		return written, err
	}
	if details.bodyBytes < 0 && written == copyLimit {
		var extra [1]byte
		n, probeErr := progress.Read(extra[:])
		if n > 0 {
			if maxBytes-details.offset == written {
				return written, xerr.Validation(fmt.Sprintf("fs.download: response exceeds max_bytes budget of %d", maxBytes))
			}
			return written, xerr.Validation(fmt.Sprintf("fs.download: response exceeds expected_bytes size of %d", details.expectedTotal))
		}
		if probeErr != nil && !errors.Is(probeErr, io.EOF) {
			return written, probeErr
		}
	}
	return written, nil
}

func parseContentRange(value string) (start, end, total int64, err error) {
	if !strings.HasPrefix(value, "bytes ") {
		return 0, 0, 0, fmt.Errorf("invalid Content-Range %q", value)
	}
	positions, totalText, ok := strings.Cut(strings.TrimPrefix(value, "bytes "), "/")
	if !ok {
		return 0, 0, 0, fmt.Errorf("invalid Content-Range %q", value)
	}
	startText, endText, ok := strings.Cut(positions, "-")
	if !ok {
		return 0, 0, 0, fmt.Errorf("invalid Content-Range %q", value)
	}
	start, err = strconv.ParseInt(startText, 10, 64)
	if err != nil || start < 0 {
		return 0, 0, 0, fmt.Errorf("invalid Content-Range start in %q", value)
	}
	end, err = strconv.ParseInt(endText, 10, 64)
	if err != nil || end < start {
		return 0, 0, 0, fmt.Errorf("invalid Content-Range end in %q", value)
	}
	total = -1
	if totalText != "*" {
		total, err = strconv.ParseInt(totalText, 10, 64)
		if err != nil || total <= end {
			return 0, 0, 0, fmt.Errorf("invalid Content-Range total in %q", value)
		}
	}
	return start, end, total, nil
}

type downloadProgressReader struct {
	reader          io.Reader
	ctx             context.Context
	filename        string
	completedBefore int64
	initialBytes    int64
	currentBytes    int64
	fileExpected    int64
	total           int64
	nextReport      int64
}

func (r *downloadProgressReader) Read(buffer []byte) (int, error) {
	n, err := r.reader.Read(buffer)
	if n > 0 {
		r.currentBytes += int64(n)
		fileCurrent := r.initialBytes + r.currentBytes
		if r.nextReport == 0 {
			r.nextReport = downloadProgressInterval
		}
		if fileCurrent >= r.nextReport || (r.fileExpected > 0 && fileCurrent >= r.fileExpected) {
			overall := r.completedBefore + fileCurrent
			if r.total > 0 && overall > r.total {
				overall = r.total
			}
			reportDownloadProgress(r.ctx, overall, r.total, fmt.Sprintf("Downloading %s: %d bytes", r.filename, fileCurrent), r.filename)
			for r.nextReport <= fileCurrent {
				r.nextReport += downloadProgressInterval
			}
		}
	}
	return n, err
}

func reportDownloadProgress(ctx context.Context, current, total int64, message, filename string) {
	metadata := map[string]any{"kind": "step", "source": "fs.download"}
	if filename != "" {
		metadata["path"] = filename
	}
	xctx.ReportProgress(ctx, xctx.Progress{Current: current, Total: total, Unit: "bytes", Message: message, Metadata: metadata})
}

func writeDownloadReceipt(root *xfs.Root, target string, result DownloadResult, provenance map[string]any) error {
	payload := map[string]any{
		"downloads":         result.Files,
		"total_bytes":       result.TotalBytes,
		"transferred_bytes": result.TransferredBytes,
	}
	if provenance != nil {
		payload["provenance"] = provenance
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	return root.WriteFileAtomic(target, append(data, '\n'), 0o644)
}
