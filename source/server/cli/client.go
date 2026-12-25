package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type APIResponse struct {
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type Client struct {
	BaseURL    string
	LANBaseURL string
	HTTP       *http.Client
	CSRFToken  string
	Timeout    time.Duration
}

type BackendUnreachableError struct {
	Err error
}

func (e *BackendUnreachableError) Error() string {
	return fmt.Sprintf("无法连接 kamiyadown 后端：%s", RedactSecrets(e.Err.Error()))
}
func (e *BackendUnreachableError) Unwrap() error { return e.Err }

func ResolveDefaultServerURL(dataDir string) string {
	if env := strings.TrimSpace(os.Getenv("KAMIYADOWN_SERVER")); env != "" {
		return strings.TrimRight(env, "/")
	}
	if dataDir != "" {
		cfgPath := filepath.Join(dataDir, "service-config.json")
		if raw, err := os.ReadFile(cfgPath); err == nil {
			var cfg struct {
				Port int `json:"port"`
			}
			if json.Unmarshal(raw, &cfg) == nil && cfg.Port > 0 && cfg.Port <= 65535 {
				return fmt.Sprintf("http://127.0.0.1:%d", cfg.Port)
			}
		}
	}
	return "http://127.0.0.1:8098"
}

func NewClient(baseURL, lanBaseURL string, timeout time.Duration) (*Client, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return nil, errors.New("后端地址不能为空")
	}
	if _, err := url.ParseRequestURI(baseURL); err != nil {
		return nil, fmt.Errorf("后端地址无效：%s", baseURL)
	}
	lanBaseURL = strings.TrimRight(strings.TrimSpace(lanBaseURL), "/")
	if lanBaseURL != "" {
		if _, err := url.ParseRequestURI(lanBaseURL); err != nil {
			return nil, fmt.Errorf("LAN 地址无效：%s", lanBaseURL)
		}
	}
	jar, _ := cookiejar.New(nil)
	return &Client{
		BaseURL:    baseURL,
		LANBaseURL: lanBaseURL,
		HTTP: &http.Client{
			Jar: jar,
		},
		Timeout: timeout,
	}, nil
}

func (c *Client) effectiveLANBase() string {
	if c.LANBaseURL != "" {
		return c.LANBaseURL
	}
	return c.BaseURL
}

func (c *Client) DoJSON(ctx context.Context, useLAN bool, method, path string, query url.Values, body any, out any) (*APIResponse, error) {
	base := c.BaseURL
	if useLAN {
		base = c.effectiveLANBase()
	}
	target := base + path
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
		if useLAN && c.CSRFToken != "" && method != http.MethodGet && method != http.MethodHead {
			req.Header.Set("X-CSRF-Token", c.CSRFToken)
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

	dataBytes, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return nil, err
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

func (c *Client) DownloadToFile(ctx context.Context, useLAN bool, path string, query url.Values, outPath string) (int64, error) {
	base := c.BaseURL
	if useLAN {
		base = c.effectiveLANBase()
	}
	target := base + path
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
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return 0, fmt.Errorf("下载失败（HTTP %d）：%s", resp.StatusCode, RedactSecrets(strings.TrimSpace(string(body))))
	}
	if dir := filepath.Dir(outPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return 0, err
		}
	}
	tmpPath := outPath + ".kdown.part"
	f, err := os.Create(tmpPath)
	if err != nil {
		return 0, err
	}
	n, copyErr := io.Copy(f, resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return 0, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return 0, closeErr
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		_ = os.Remove(tmpPath)
		return 0, err
	}
	return n, nil
}
