package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"kamiyadown/service"
	"kamiyadown/util"
)

type APIResponse struct {
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type Client struct {
	BaseURL           string
	HTTP              *http.Client
	Timeout           time.Duration
	ExpectedDataDirID string
}

type BackendUnreachableError struct {
	Err error
}

func (e *BackendUnreachableError) Error() string {
	return fmt.Sprintf("无法连接 kamiyadown 本机后端：%s", RedactSecrets(e.Err.Error()))
}
func (e *BackendUnreachableError) Unwrap() error { return e.Err }

type IncompatibleBackendError struct {
	Reason string
}

func (e *IncompatibleBackendError) Error() string {
	return fmt.Sprintf("本机端口服务不兼容：%s", RedactSecrets(e.Reason))
}

type FileExistsError struct {
	Path string
}

func (e *FileExistsError) Error() string {
	return fmt.Sprintf("目标文件已存在并已保留：%s", e.Path)
}

type ExpectedContentKind int

const (
	ContentMedia ExpectedContentKind = iota
	ContentDanmakuASS
	ContentCSV
)

type DownloadFileOptions struct {
	Overwrite    bool
	ExpectedKind ExpectedContentKind
}

func allocateEphemeralLoopbackURL() string {
	for i := 0; i < 4; i++ {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "http://127.0.0.1:0"
		}
		tcp, ok := ln.Addr().(*net.TCPAddr)
		_ = ln.Close()
		if ok && tcp != nil && tcp.Port != 8098 {
			return fmt.Sprintf("http://127.0.0.1:%d", tcp.Port)
		}
	}
	return "http://127.0.0.1:0"
}

func readValidatedLockMetaURL(lockPath, effectiveDir string) (string, bool) {
	info, err := os.Lstat(lockPath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", false
	}
	raw, err := os.ReadFile(lockPath)
	if err != nil {
		return "", false
	}
	var meta struct {
		App       string `json:"app"`
		Mode      string `json:"mode"`
		DataDirID string `json:"dataDirId"`
		Host      string `json:"host"`
		Port      int    `json:"port"`
	}
	if json.Unmarshal(raw, &meta) != nil || meta.Port <= 0 || meta.Port > 65535 {
		return "", false
	}
	if meta.App != "" && meta.App != service.AppName {
		return "", false
	}
	if meta.Mode != "" && meta.Mode != service.LocalMode {
		return "", false
	}
	if strings.TrimSpace(meta.DataDirID) != "" && meta.DataDirID != service.ComputeDataDirID(effectiveDir) {
		return "", false
	}
	h := strings.Trim(strings.TrimSpace(meta.Host), "[]")
	if h == "" {
		h = "127.0.0.1"
	}
	candidate := "http://" + net.JoinHostPort(h, strconv.Itoa(meta.Port))
	if _, _, ok := isLoopbackURL(candidate); !ok {
		return "", false
	}
	return candidate, true
}

// removeStaleLockMetaLocked removes backend.lock.json only while the caller holds service.mutex.
// Unrelated JSON files with a different non-empty app name are preserved.
func removeStaleLockMetaLocked(lockPath string) {
	info, err := os.Lstat(lockPath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return
	}
	if raw, rerr := os.ReadFile(lockPath); rerr == nil {
		var meta struct {
			App string `json:"app"`
		}
		if json.Unmarshal(raw, &meta) == nil && meta.App != "" && meta.App != service.AppName {
			return
		}
	}
	_ = os.Remove(lockPath)
}

func ResolveDefaultServerURL(dataDir string) string {
	if env := strings.TrimSpace(os.Getenv("KAMIYADOWN_SERVER")); env != "" {
		return strings.TrimRight(env, "/")
	}
	hasExplicitDir := strings.TrimSpace(dataDir) != ""
	effectiveDir := strings.TrimSpace(dataDir)
	if !hasExplicitDir {
		if res, err := ResolveCLIDefaultPaths(""); err == nil {
			effectiveDir = res.DataDir
		}
	}
	if effectiveDir != "" {
		lockPath := filepath.Join(effectiveDir, "backend.lock.json")
		if info, statErr := os.Lstat(lockPath); statErr == nil && info.Mode().IsRegular() {
			// Only inspect/trust backend.lock.json on real lock contention (lerr == nil && !acquired).
			// On mutex diagnostic/open error (lerr != nil), fail closed: never trust or delete lockPath.
			mutexPath := filepath.Join(effectiveDir, "service.mutex")
			fl, acquired, lerr := service.TryAcquireFileLock(mutexPath)
			switch {
			case lerr != nil:
				// Fail closed on lock diagnostic/open error.
			case acquired:
				removeStaleLockMetaLocked(lockPath)
				_ = fl.Release()
			default:
				// Real lock contention: re-read and validate the CURRENT lock metadata.
				if candidate, ok := readValidatedLockMetaURL(lockPath, effectiveDir); ok {
					return candidate
				}
			}
		}
		cfgPath := filepath.Join(effectiveDir, "service-config.json")
		if cfg, found, err := service.LoadServiceConfig(cfgPath); err == nil && found && cfg.Port > 0 && cfg.Port <= 65535 {
			return fmt.Sprintf("http://127.0.0.1:%d", cfg.Port)
		}
		// Never fall through to live port 8098 when an explicit fresh --data-dir was requested.
		if hasExplicitDir {
			return allocateEphemeralLoopbackURL()
		}
	}
	return "http://127.0.0.1:8098"
}

func NewClient(baseURL string, timeout time.Duration) (*Client, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return nil, errors.New("后端地址不能为空")
	}
	u, err := url.ParseRequestURI(baseURL)
	if err != nil {
		return nil, fmt.Errorf("后端地址无效：%s", baseURL)
	}
	if _, _, ok := isLoopbackURL(baseURL); !ok {
		return nil, fmt.Errorf("拒绝连接非回环后端地址 %q：kamiyadown CLI 仅允许本机回环（127.0.0.1 / ::1 / localhost）", u.Host)
	}
	if strings.EqualFold(u.Hostname(), "localhost") {
		if p := u.Port(); p != "" {
			u.Host = net.JoinHostPort("127.0.0.1", p)
		} else {
			u.Host = "127.0.0.1"
		}
		baseURL = strings.TrimRight(u.String(), "/")
	}
	jar, _ := cookiejar.New(nil)
	return &Client{
		BaseURL: baseURL,
		HTTP: &http.Client{
			Jar: jar,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		Timeout: timeout,
	}, nil
}

// VerifyIdentity checks /api/health strictly before any non-health API read or write.
func (c *Client) VerifyIdentity(ctx context.Context) error {
	if _, _, ok := isLoopbackURL(c.BaseURL); !ok {
		return &IncompatibleBackendError{Reason: "拒绝连接非回环地址"}
	}
	timeout := c.Timeout
	if timeout <= 0 || timeout > 1500*time.Millisecond {
		timeout = 1500 * time.Millisecond
	}
	ok, incompatErr, netErr := probeBackendHealthDetailed(ctx, c.BaseURL, c.ExpectedDataDirID, timeout)
	if incompatErr != nil {
		return incompatErr
	}
	if netErr != nil {
		return &BackendUnreachableError{Err: netErr}
	}
	if !ok {
		return &IncompatibleBackendError{Reason: "健康检查未通过"}
	}
	return nil
}

func (c *Client) DoJSON(ctx context.Context, method, path string, query url.Values, body any, out any) (*APIResponse, error) {
	if _, _, ok := isLoopbackURL(c.BaseURL); !ok {
		return nil, &IncompatibleBackendError{Reason: "拒绝连接非回环地址"}
	}
	if path != "/api/health" {
		if err := c.VerifyIdentity(ctx); err != nil {
			return nil, err
		}
	}
	target := c.BaseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	var rawBody []byte
	if body != nil {
		var err error
		rawBody, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}

	// Retry only idempotent GET requests briefly on transient network errors.
	maxAttempts := 1
	if method == http.MethodGet {
		maxAttempts = 2
	}
	var resp *http.Response
	var reqErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(150 * time.Millisecond):
			}
		}
		var rdr io.Reader
		if rawBody != nil {
			rdr = bytes.NewReader(rawBody)
		}
		req, err := http.NewRequestWithContext(ctx, method, target, rdr)
		if err != nil {
			return nil, err
		}
		if rawBody != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, reqErr = c.HTTP.Do(req)
		if reqErr == nil {
			break
		}
		if errors.Is(reqErr, context.Canceled) || errors.Is(reqErr, context.DeadlineExceeded) {
			return nil, reqErr
		}
	}
	if reqErr != nil {
		return nil, &BackendUnreachableError{Err: reqErr}
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, &IncompatibleBackendError{Reason: fmt.Sprintf("拒绝跟随 HTTP %d 重定向", resp.StatusCode)}
	}

	dataBytes, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return nil, err
	}
	if path == "/api/health" {
		if verr := validateHealthPayload(dataBytes, resp.StatusCode, c.ExpectedDataDirID); verr != nil {
			return nil, verr
		}
	}
	var api APIResponse
	if err := json.Unmarshal(dataBytes, &api); err != nil {
		snippet := RedactSecrets(strings.TrimSpace(string(dataBytes)))
		if len(snippet) > 160 {
			snippet = snippet[:160] + "…"
		}
		return nil, fmt.Errorf("后端返回非 JSON 响应（HTTP %d）：%s", resp.StatusCode, snippet)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return &api, &AuthRequiredError{Message: api.Message}
	}
	if out != nil && len(api.Data) > 0 && string(api.Data) != "null" {
		if err := json.Unmarshal(api.Data, out); err != nil && api.Success {
			return &api, fmt.Errorf("解析后端返回数据失败：%w", err)
		}
	}
	return &api, nil
}

var commitNoOverwriteMove = util.MoveFileNoOverwrite

// ValidateFileDestination verifies before downloading or exporting that outPath is safe
// and will not clobber an existing file unless overwrite is explicitly requested.
func ValidateFileDestination(outPath string, overwrite bool) error {
	if err := util.ValidateDestinationPath(outPath, overwrite); err != nil {
		if errors.Is(err, util.ErrAtomicTargetExists) {
			return &FileExistsError{Path: outPath}
		}
		return err
	}
	return nil
}

func commitTempFileWithMove(tmpPath, outPath string, overwrite bool, moveFn func(src, dst string) error) error {
	if strings.TrimSpace(tmpPath) == "" {
		return errors.New("临时文件路径不能为空")
	}
	if filepath.Clean(tmpPath) == filepath.Clean(outPath) {
		return errors.New("临时文件路径与目标路径相同")
	}
	if err := ValidateFileDestination(outPath, overwrite); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if overwrite {
		if err := os.Rename(tmpPath, outPath); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
		return nil
	}
	if moveFn == nil {
		moveFn = util.MoveFileNoOverwrite
	}
	if err := moveFn(tmpPath, outPath); err != nil {
		_ = os.Remove(tmpPath)
		if errors.Is(err, util.ErrAtomicTargetExists) || errors.Is(err, os.ErrExist) {
			return &FileExistsError{Path: outPath}
		}
		return err
	}
	return nil
}

// CommitTempFile atomically commits tmpPath to outPath using the shared fail-closed
// native no-replace primitive (no Lstat+Rename TOCTOU or copy-to-existing fallback).
func CommitTempFile(tmpPath, outPath string, overwrite bool) error {
	return commitTempFileWithMove(tmpPath, outPath, overwrite, commitNoOverwriteMove)
}

type prefixSniffWriter struct {
	dst   io.Writer
	limit int
	buf   bytes.Buffer
}

func (w *prefixSniffWriter) Write(p []byte) (int, error) {
	if rem := w.limit - w.buf.Len(); rem > 0 {
		take := p
		if len(take) > rem {
			take = take[:rem]
		}
		_, _ = w.buf.Write(take)
	}
	return w.dst.Write(p)
}

func validateContentType(contentType string, kind ExpectedContentKind) error {
	ct := strings.TrimSpace(contentType)
	if ct == "" {
		return nil
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return nil
	}
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	switch mediaType {
	case "text/html", "application/xhtml+xml", "application/json", "text/json":
		return fmt.Errorf("服务端返回了非预期的响应类型（%s）", mediaType)
	case "text/plain":
		if kind == ContentMedia {
			return fmt.Errorf("服务端返回了纯文本而非媒体文件（%s）", mediaType)
		}
	}
	return nil
}

func validateSniffedPayload(prefix []byte, kind ExpectedContentKind) error {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(prefix, []byte{0xEF, 0xBB, 0xBF}))
	low := strings.ToLower(string(trimmed))
	if strings.HasPrefix(low, "<!doctype html") || strings.HasPrefix(low, "<html") {
		return errors.New("服务端返回了 HTML 页面而非目标文件")
	}
	if strings.HasPrefix(low, "{") && kind != ContentCSV {
		var api APIResponse
		if err := json.Unmarshal(trimmed, &api); err == nil && (api.Message != "" || !api.Success) {
			if api.Message != "" {
				return fmt.Errorf("服务端返回错误响应：%s", RedactSecrets(api.Message))
			}
			return errors.New("服务端返回了 JSON 错误响应而非目标文件")
		}
		if kind == ContentMedia || kind == ContentDanmakuASS {
			return errors.New("服务端返回了 JSON 数据而非目标文件")
		}
	}
	if kind == ContentDanmakuASS {
		if !strings.Contains(low, "[script info]") && !strings.Contains(low, "[events]") {
			return errors.New("服务端返回内容不是有效的 ASS 弹幕字幕文件")
		}
	}
	return nil
}

func (c *Client) DownloadToFile(ctx context.Context, path string, query url.Values, outPath string, opts DownloadFileOptions) (int64, error) {
	if err := c.VerifyIdentity(ctx); err != nil {
		return 0, err
	}
	if err := ValidateFileDestination(outPath, opts.Overwrite); err != nil {
		return 0, err
	}
	target := c.BaseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return 0, err
		}
		return 0, &BackendUnreachableError{Err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return 0, &IncompatibleBackendError{Reason: fmt.Sprintf("拒绝跟随 HTTP %d 重定向", resp.StatusCode)}
	}
	if resp.StatusCode == http.StatusUnauthorized {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		var api APIResponse
		msg := strings.TrimSpace(string(body))
		if json.Unmarshal(body, &api) == nil && api.Message != "" {
			msg = api.Message
		}
		return 0, &AuthRequiredError{Message: msg}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return 0, fmt.Errorf("下载失败（HTTP %d）：%s", resp.StatusCode, RedactSecrets(strings.TrimSpace(string(body))))
	}
	if err := validateContentType(resp.Header.Get("Content-Type"), opts.ExpectedKind); err != nil {
		return 0, err
	}
	dir := filepath.Dir(outPath)
	if dir == "" {
		dir = "."
	}
	if dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return 0, err
		}
	}
	if err := ValidateFileDestination(outPath, opts.Overwrite); err != nil {
		return 0, err
	}
	f, err := os.CreateTemp(dir, ".kdown-*.tmp")
	if err != nil {
		return 0, err
	}
	tmpPath := f.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	sw := &prefixSniffWriter{dst: f, limit: 4096}
	n, copyErr := io.Copy(sw, resp.Body)
	if copyErr != nil {
		_ = f.Close()
		return 0, copyErr
	}
	if n == 0 {
		_ = f.Close()
		return 0, errors.New("服务端返回了空文件")
	}
	if resp.ContentLength >= 0 && n != resp.ContentLength {
		_ = f.Close()
		return 0, fmt.Errorf("下载文件长度不完整（已收到 %d / %d 字节）", n, resp.ContentLength)
	}
	if err := validateSniffedPayload(sw.buf.Bytes(), opts.ExpectedKind); err != nil {
		_ = f.Close()
		return 0, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return 0, err
	}
	if err := f.Close(); err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := CommitTempFile(tmpPath, outPath, opts.Overwrite); err != nil {
		return 0, err
	}
	committed = true
	return n, nil
}
