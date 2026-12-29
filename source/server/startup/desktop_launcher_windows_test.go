//go:build windows

// SPDX-License-Identifier: AGPL-3.0-only
package startup

import (
	"strings"
	"testing"
)

func TestDesktopLauncherCommand(t *testing.T) {
	opts := LaunchOptions{Port: 53123, DataDir: `C:\合成 数据\profile`, Headless: true}
	native, err := commandForDesktop(`C:\fixture\service.exe`, `C:\fixture\KamiyaDown.exe`, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(native, `"C:\fixture\KamiyaDown.exe" --background`) || !strings.Contains(native, `--data-dir "C:\合成 数据\profile"`) || strings.Contains(native, "--headless") || strings.Contains(native, "--port") {
		t.Fatal(native)
	}
	service, err := commandForDesktop(`C:\fixture\service.exe`, "", opts)
	original, _ := commandForWithOptions(`C:\fixture\service.exe`, opts)
	if err != nil || service != original {
		t.Fatalf("service changed: %q %v", service, err)
	}
	if _, err := commandForDesktop("service", "bad\nlauncher", opts); err == nil {
		t.Fatal("invalid launcher accepted")
	}
	if opts.Port != 53123 || !opts.Headless {
		t.Fatal("caller options changed")
	}
}
