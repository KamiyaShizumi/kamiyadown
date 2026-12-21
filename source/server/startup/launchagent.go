package startup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	DefaultMacLaunchAgentLabel = "com.kamiyashizumi.kamiyadown"
	MacUserLoginScopeNote      = "macOS 用户级登录自启（默认关闭，仅当前用户登录后在后台运行，支持崩溃自动重启；不等同于未登录开机时的系统级 LaunchDaemon）。macOS 13+ 签名应用推荐优先使用 Apple SMAppService，当前跨平台构建采用用户级 ~/Library/LaunchAgents plist 适配。"
)

// LaunchctlRunner abstracts macOS launchctl load/unload for isolated unit testing.
type LaunchctlRunner interface {
	Load(plistPath string) error
	Unload(plistPath string) error
}

type noopLaunchctlRunner struct{}

func (noopLaunchctlRunner) Load(string) error   { return nil }
func (noopLaunchctlRunner) Unload(string) error { return nil }

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;").Replace(s)
}

// BuildLaunchAgentPlist builds a user-level macOS LaunchAgent plist running in background mode.
// It uses KeepAlive.SuccessfulExit=false for crash recovery without installing a root LaunchDaemon.
func BuildLaunchAgentPlist(label, executable, dataDir string) (string, error) {
	if label == "" || strings.ContainsAny(label, "\r\n\x00/\\") {
		return "", errors.New("无效的 LaunchAgent 标签")
	}
	if executable == "" || strings.ContainsAny(executable, "\r\n\x00") {
		return "", errors.New("无法确定应用程序路径")
	}
	args := []string{executable, "--background"}
	if strings.TrimSpace(dataDir) != "" {
		args = append(args, "--data-dir", dataDir)
	}
	var argXML strings.Builder
	for _, a := range args {
		argXML.WriteString("    <string>")
		argXML.WriteString(xmlEscape(a))
		argXML.WriteString("</string>\n")
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
%s  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
</dict>
</plist>
`, xmlEscape(label), argXML.String()), nil
}

// LaunchAgentAdapter implements opt-in user-level macOS autostart cleanly for both
// darwin production code and cross-platform temp-dir unit tests.
type LaunchAgentAdapter struct {
	PlistPath string
	Label     string
	DataDir   string
	Runner    LaunchctlRunner
}

func (a LaunchAgentAdapter) runner() LaunchctlRunner {
	if a.Runner != nil {
		return a.Runner
	}
	return noopLaunchctlRunner{}
}

func (a LaunchAgentAdapter) label() string {
	if a.Label != "" {
		return a.Label
	}
	return DefaultMacLaunchAgentLabel
}

func (a LaunchAgentAdapter) Status(executable string) (Status, error) {
	st := Status{
		Supported: true,
		Scope:     "user-login",
		Mechanism: "macOS LaunchAgent (~/Library/LaunchAgents)",
		ScopeNote: MacUserLoginScopeNote,
	}
	data, err := os.ReadFile(a.PlistPath)
	if os.IsNotExist(err) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	content := string(data)
	needle := "<string>" + xmlEscape(executable) + "</string>"
	st.Enabled = strings.Contains(content, needle)
	st.OtherCopy = !st.Enabled && strings.Contains(content, "<string>")
	if st.OtherCopy {
		st.Message = "另一位置的 kamiyadown 已设置登录自启。开启后将改为当前版本。"
	}
	return st, nil
}

func (a LaunchAgentAdapter) Set(executable string, enabled bool) (Status, error) {
	cur, err := a.Status(executable)
	if err != nil {
		return Status{Supported: true, Scope: "user-login", Mechanism: "macOS LaunchAgent (~/Library/LaunchAgents)", ScopeNote: MacUserLoginScopeNote}, err
	}
	if enabled {
		if cur.Enabled {
			return cur, nil // idempotent
		}
		prevData, readErr := os.ReadFile(a.PlistPath)
		hadPrev := readErr == nil
		plist, perr := BuildLaunchAgentPlist(a.label(), executable, a.DataDir)
		if perr != nil {
			return cur, perr
		}
		if err := os.MkdirAll(filepath.Dir(a.PlistPath), 0755); err != nil {
			return cur, err
		}
		tmp := a.PlistPath + ".tmp"
		if err := os.WriteFile(tmp, []byte(plist), 0644); err != nil {
			return cur, err
		}
		if err := os.Rename(tmp, a.PlistPath); err != nil {
			_ = os.Remove(tmp)
			return cur, err
		}
		if err := a.runner().Load(a.PlistPath); err != nil {
			// Roll back file to prior state on load failure.
			if hadPrev {
				_ = os.WriteFile(a.PlistPath, prevData, 0644)
			} else {
				_ = os.Remove(a.PlistPath)
			}
			return cur, fmt.Errorf("注册 LaunchAgent 失败：%w", err)
		}
		return a.Status(executable)
	}

	// Disable: only remove if registered for THIS executable (preserve another copy).
	if !cur.Enabled {
		return cur, nil // idempotent / preserves other copy
	}
	if err := a.runner().Unload(a.PlistPath); err != nil {
		return cur, fmt.Errorf("卸载 LaunchAgent 失败：%w", err)
	}
	if err := os.Remove(a.PlistPath); err != nil && !os.IsNotExist(err) {
		return cur, err
	}
	return a.Status(executable)
}
