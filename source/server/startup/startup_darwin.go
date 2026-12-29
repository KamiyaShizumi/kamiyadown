//go:build darwin

package startup

import (
	"os"
	"os/exec"
	"path/filepath"
)

type darwinLaunchctlRunner struct{}

func (darwinLaunchctlRunner) Load(plistPath string) error {
	_ = exec.Command("launchctl", "unload", plistPath).Run()
	return exec.Command("launchctl", "load", plistPath).Run()
}

func (darwinLaunchctlRunner) Unload(plistPath string) error {
	return exec.Command("launchctl", "unload", plistPath).Run()
}

func darwinAdapter() (LaunchAgentAdapter, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return LaunchAgentAdapter{}, err
	}
	opts := GetLaunchOptions()
	if os.Getenv("KAMIYADOWN_DESKTOP_LAUNCHER") != "" { opts.Headless = false; opts.Port = 0 }
	return LaunchAgentAdapter{
		PlistPath: filepath.Join(home, "Library", "LaunchAgents", DefaultMacLaunchAgentLabel+".plist"),
		Label:     DefaultMacLaunchAgentLabel,
		DataDir:   opts.DataDir,
		Port:      opts.Port,
		Headless:  opts.Headless,
		Runner:    darwinLaunchctlRunner{},
	}, nil
}

func Get() (Status, error) {
	executable, err := os.Executable()
	if launcher := os.Getenv("KAMIYADOWN_DESKTOP_LAUNCHER"); launcher != "" { executable = launcher }
	if err != nil {
		return Status{Supported: true, Scope: "user-login", Mechanism: "macOS LaunchAgent (~/Library/LaunchAgents)", ScopeNote: MacUserLoginScopeNote}, err
	}
	adapter, err := darwinAdapter()
	if err != nil {
		return Status{Supported: true, Scope: "user-login", Mechanism: "macOS LaunchAgent (~/Library/LaunchAgents)", ScopeNote: MacUserLoginScopeNote}, err
	}
	return adapter.Status(executable)
}

func Set(enabled bool) (Status, error) {
	executable, err := os.Executable()
	if launcher := os.Getenv("KAMIYADOWN_DESKTOP_LAUNCHER"); launcher != "" { executable = launcher }
	if err != nil {
		return Status{}, err
	}
	adapter, err := darwinAdapter()
	if err != nil {
		return Status{}, err
	}
	return adapter.Set(executable, enabled)
}
