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

// ResolveCLIDefaultPaths resolves runtime paths using the exact same service.ResolvePaths
// rules as the backend binary so default mode targets the correct platform data dir and port.
func ResolveCLIDefaultPaths(dataDir string) (service.ResolvedPaths, error) {
	exePath, err := findBackendBinary()
	if err != nil || strings.TrimSpace(exePath) == "" {
		exePath, err = os.Executable()
		if err != nil {
			return service.ResolvedPaths{}, err
		}
	}
	cfgDir, _ := os.UserConfigDir()
	homeDir, _ := os.UserHomeDir()
	return service.ResolvePaths(service.PathEnv{
		GOOS:          runtime.GOOS,
		ExePath:       exePath,
		UserConfigDir: cfgDir,
		UserHomeDir:   homeDir,
		FlagDataDir:   dataDir,
	})
}

// ResolveExpectedDataDirID determines the expected backend dataDirId hash.
//   - Explicit --data-dir: always enforce that exact directory's hash.
//   - Default local mode (no explicit --server): enforce the platform default resolved DataDir hash.
//   - Explicit --server without --data-dir: return "" (still requires a non-empty dataDirId).
func ResolveExpectedDataDirID(explicitServer bool, dataDir string) string {
	if strings.TrimSpace(dataDir) != "" {
		return service.ComputeDataDirID(dataDir)
	}
	if !explicitServer {
		if res, err := ResolveCLIDefaultPaths(""); err == nil && strings.TrimSpace(res.DataDir) != "" {
			return service.ComputeDataDirID(res.DataDir)
		}
	}
	return ""
}

func validateHealthPayload(raw []byte, statusCode int, expectedDataDirID string) error {
	if statusCode >= 300 && statusCode < 400 {
		return &IncompatibleBackendError{Reason: fmt.Sprintf("健康检查返回 HTTP %d 重定向（已拒绝）", statusCode)}
	}
	if statusCode != http.StatusOK {
		return &IncompatibleBackendError{Reason: fmt.Sprintf("健康检查返回非 200 状态（HTTP %d）", statusCode)}
	}
	var payload struct {
		Success bool `json:"success"`
		Data    struct {
			OK              bool   `json:"ok"`
			App             string `json:"app"`
			Mode            string `json:"mode"`
			Version         string `json:"version"`
			ProtocolVersion int    `json:"protocolVersion"`
			DataDirID       string `json:"dataDirId"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return &IncompatibleBackendError{Reason: "健康检查响应不是有效的 kamiyadown JSON"}
	}
	if !payload.Success || !payload.Data.OK {
		return &IncompatibleBackendError{Reason: "健康检查未报告 ok=true"}
	}
	if payload.Data.App != service.AppName {
		return &IncompatibleBackendError{Reason: fmt.Sprintf("服务身份不匹配（app=%q，期望 %q）", payload.Data.App, service.AppName)}
	}
	if payload.Data.Mode != service.LocalMode {
		return &IncompatibleBackendError{Reason: fmt.Sprintf("服务模式不匹配（mode=%q，期望 %q）", payload.Data.Mode, service.LocalMode)}
	}
	if payload.Data.Version != common.VersionTag {
		return &IncompatibleBackendError{Reason: fmt.Sprintf("服务版本不兼容（version=%q，期望 %q）", payload.Data.Version, common.VersionTag)}
	}
	if payload.Data.ProtocolVersion != service.ProtocolVersion {
		return &IncompatibleBackendError{Reason: fmt.Sprintf("服务协议版本不兼容（protocolVersion=%d，期望 %d）", payload.Data.ProtocolVersion, service.ProtocolVersion)}
	}
	if strings.TrimSpace(payload.Data.DataDirID) == "" {
		return &IncompatibleBackendError{Reason: "健康检查缺少数据目录标识（dataDirId）"}
	}
	if expectedDataDirID != "" && payload.Data.DataDirID != expectedDataDirID {
		return &IncompatibleBackendError{Reason: "服务数据目录标识（dataDirId）与目标数据目录不匹配"}
	}
	return nil
}

func probeBackendHealthDetailed(ctx context.Context, serverURL, expectedDataDirID string, timeout time.Duration) (ok bool, incompatErr error, netErr error) {
	if _, _, isLoop := isLoopbackURL(serverURL); !isLoop {
		return false, &IncompatibleBackendError{Reason: "拒绝探测非回环地址"}, nil
	}
	if timeout <= 0 {
		timeout = 1200 * time.Millisecond
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, strings.TrimRight(serverURL, "/")+"/api/health", nil)
	if err != nil {
		return false, nil, err
	}
	c := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := c.Do(req)
	if err != nil {
		return false, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return false, &IncompatibleBackendError{Reason: fmt.Sprintf("健康检查返回 HTTP %d 重定向（已拒绝）", resp.StatusCode)}, nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return false, nil, err
	}
	if verr := validateHealthPayload(raw, resp.StatusCode, expectedDataDirID); verr != nil {
		return false, verr, nil
	}
	return true, nil, nil
}

// ProbeBackendHealth performs a strict, redirect-disabled identity check against /api/health.
// Returns (true, nil) only if a matching kamiyadown local backend answers.
// Returns (false, &IncompatibleBackendError{}) if a wrong service, redirect, version, protocol, or dataDirId answers.
// Returns (false, nil) if the port is simply unreachable (connection refused / timeout).
func ProbeBackendHealth(ctx context.Context, serverURL, expectedDataDirID string, timeout time.Duration) (bool, error) {
	ok, incompatErr, _ := probeBackendHealthDetailed(ctx, serverURL, expectedDataDirID, timeout)
	if incompatErr != nil {
		return false, incompatErr
	}
	return ok, nil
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
	if res, err := ResolveCLIDefaultPaths(dataDir); err == nil && strings.TrimSpace(res.DataDir) != "" {
		return res.DataDir
	}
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
	expectedID := ResolveExpectedDataDirID(false, dataDir)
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
