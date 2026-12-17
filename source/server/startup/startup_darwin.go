//go:build darwin

package startup

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const launchAgentLabel = "com.kamiyashizumi.kamiyadown"

func plistPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", launchAgentLabel+".plist"), nil
}

func buildPlist(executable string) string {
	esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(executable)
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>--background</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
</dict>
</plist>
`, launchAgentLabel, esc)
}

func Get() (Status, error) {
	executable, err := os.Executable()
	if err != nil {
		return Status{Supported: true}, err
	}
	path, err := plistPath()
	if err != nil {
		return Status{Supported: true}, err
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return Status{Supported: true, Enabled: false}, nil
	}
	if err != nil {
		return Status{Supported: true}, err
	}
	content := string(data)
	enabled := strings.Contains(content, "<string>"+executable+"</string>")
	other := !enabled && strings.Contains(content, "<string>")
	msg := ""
	if other {
		msg = "另一位置的 kamiyadown 已设置自启。开启后将改为当前版本。"
	}
	return Status{Supported: true, Enabled: enabled, OtherCopy: other, Message: msg}, nil
}

func Set(enabled bool) (Status, error) {
	executable, err := os.Executable()
	if err != nil {
		return Status{}, err
	}
	path, err := plistPath()
	if err != nil {
		return Status{}, err
	}
	if enabled {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return Status{}, err
		}
		if err := os.WriteFile(path, []byte(buildPlist(executable)), 0644); err != nil {
			return Status{}, err
		}
	} else {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return Status{}, err
		}
	}
	return Get()
}
