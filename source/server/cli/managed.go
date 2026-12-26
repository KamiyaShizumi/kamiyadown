// SPDX-License-Identifier: AGPL-3.0-only
package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"kamiyadown/common"
	"kamiyadown/service"
)

func isLoopbackURL(raw string) (host string, port string, ok bool) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", "", false
	}
	h := u.Hostname()
	if strings.EqualFold(h, "localhost") {
		p := u.Port()
		if p == "" {
			p = "8098"
		}
		return "127.0.0.1", p, true
	}
	ip := net.ParseIP(h)
	if ip == nil || !ip.IsLoopback() {
		return "", "", false
	}
	p := u.Port()
	if p == "" {
		p = "8098"
	}
	return ip.String(), p, true
}

// ProbeBackendHealth performs a strict, redirect-disabled identity check against /api/health.
// Returns (true, nil) only if a matching kamiyadown local backend answers.
// Returns (false, &IncompatibleBackendError{}) if a wrong service, redirect, version, or dataDirId answers.
// Returns (false, nil) if the port is simply unreachable (connection refused / timeout).
func ProbeBackendHealth(ctx context.Context, serverURL, expectedDataDirID string, timeout time.Duration) (bool, error) {
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, strings.TrimRight(serverURL, "/")+"/api/health", nil)
	if err != nil {
		return false, err
	}
	c := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := c.Do(req)
	if err != nil {
		return false, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return false, &IncompatibleBackendError{Reason: fmt.Sprintf("健康检查返回 HTTP %d 重定向（已拒绝）", resp.StatusCode)}
	}
	if resp.StatusCode != http.StatusOK {
		return false, &IncompatibleBackendError{Reason: fmt.Sprintf("健康检查返回非 200 状态（HTTP %d）", resp.StatusCode)}
	}
	var payload struct {
		Success bool `json:"success"`
		Data    struct {
			OK        bool   `json:"ok"`
			App       string `json:"app"`
			Mode      string `json:"mode"`
			Version   string `json:"version"`
			DataDirID string `json:"dataDirId"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return false, &IncompatibleBackendError{Reason: "健康检查响应不是有效的 kamiyadown JSON"}
	}
	if !payload.Success || !payload.Data.OK {
		return false, &IncompatibleBackendError{Reason: "健康检查未报告 ok=true"}
	}
	if payload.Data.App != service.AppName {
		return false, &IncompatibleBackendError{Reason: fmt.Sprintf("服务身份不匹配（app=%q，期望 %q）", payload.Data.App, service.AppName)}
	}
	if payload.Data.Mode != service.LocalMode {
		return false, &IncompatibleBackendError{Reason: fmt.Sprintf("服务模式不匹配（mode=%q，期望 %q）", payload.Data.Mode, service.LocalMode)}
	}
	if payload.Data.Version != common.VersionTag {
		return false, &IncompatibleBackendError{Reason: fmt.Sprintf("服务版本不兼容（version=%q，期望 %q）", payload.Data.Version, common.VersionTag)}
	}
	if expectedDataDirID != "" && payload.Data.DataDirID != expectedDataDirID {
		return false, &IncompatibleBackendError{Reason: "服务数据目录标识（dataDirId）与 --data-dir 不匹配"}
	}
	return true, nil
}

func findBackendBinary() (string, error) {
	if env := strings.TrimSpace(os.Getenv("KAMIYADOWN_BIN")); env != "" {
		if info, err := os.Stat(env); err == nil && !info.IsDir() {
			return filepath.Abs(env)
		}
	}
	exeName := "kamiyadown"
	if runtime.GOOS == "windows" {
		exeName = "kamiyadown.exe"
	}
	if self, err := os.Executable(); err == nil {
		selfDir := filepath.Dir(self)
		candidates := []string{
			filepath.Join(selfDir, exeName),
			filepath.Join(selfDir, "..", "kamiyadown.app", "Contents", "MacOS", "kamiyadown"),
			"/Applications/kamiyadown.app/Contents/MacOS/kamiyadown",
			"/usr/bin/kamiyadown",
			"/usr/local/bin/kamiyadown",
		}
		for _, c := range candidates {
			if info, serr := os.Stat(c); serr == nil && !info.IsDir() {
				return filepath.Abs(c)
			}
		}
	}
	if p, err := exec.LookPath(exeName); err == nil {
		return filepath.Abs(p)
	}
	return "", fmt.Errorf("未找到 %s 主程序；请确保 GUI 与 CLI 安装在同一产品包中，或通过 KAMIYADOWN_BIN 指定路径", exeName)
}

func resolveLockDir(dataDir string) string {
	if strings.TrimSpace(dataDir) != "" {
		return filepath.Clean(dataDir)
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		return filepath.Join(cfgDir, "kamiyadown")
	}
	return os.TempDir()
}

// EnsureBackend ensures a local loopback kamiyadown backend is reachable.
// If not running and noAutostart is false, it acquires a cross-process mutex and launches
// a managed headless loopback instance that shuts down automatically when idle.
func EnsureBackend(ctx context.Context, serverURL, dataDir string, noAutostart bool) (bool, error) {
	if noAutostart {
		return false, nil
	}
	host, port, ok := isLoopbackURL(serverURL)
	if !ok {
		return false, fmt.Errorf("拒绝自动启动非回环地址：%s", serverURL)
	}
	expectedID := ""
	if strings.TrimSpace(dataDir) != "" {
		expectedID = service.ComputeDataDirID(dataDir)
	}
	if ok, perr := ProbeBackendHealth(ctx, serverURL, expectedID, 400*time.Millisecond); perr != nil {
		return false, perr
	} else if ok {
		return false, nil
	}
	lockDir := resolveLockDir(dataDir)
	lockPath := filepath.Join(lockDir, "cli-bootstrap.lock")
	fl, err := service.AcquireFileLock(lockPath)
	if err != nil {
		return false, err
	}
	defer func() { _ = fl.Release() }()

	// Re-probe after acquiring mutex in case another CLI invocation just started it.
	if ok, perr := ProbeBackendHealth(ctx, serverURL, expectedID, 400*time.Millisecond); perr != nil {
		return false, perr
	} else if ok {
		return false, nil
	}
	binPath, err := findBackendBinary()
	if err != nil {
		return false, err
	}
	args := []string{
		"--headless",
		"--managed-local",
		"--host", host,
		"--port", port,
		"--idle-timeout", "120s",
	}
	if strings.TrimSpace(dataDir) != "" {
		args = append(args, "--data-dir", dataDir)
	}
	cmd := exec.Command(binPath, args...)
	cmd.Dir = filepath.Dir(binPath)
	configureDetachedProc(cmd)
	if err := cmd.Start(); err != nil {
		return false, fmt.Errorf("启动受管本机后端失败：%w", err)
	}
	_ = cmd.Process.Release()

	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		if ok, perr := ProbeBackendHealth(ctx, serverURL, expectedID, 350*time.Millisecond); perr != nil {
			return true, perr
		} else if ok {
			return true, nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return true, fmt.Errorf("受管本机后端启动超时（%s）", serverURL)
}
