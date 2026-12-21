package startup

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf16"
)

const DefaultServicePort = 8098

// LaunchOptions describes the active runtime flags that opt-in autostart should inherit.
type LaunchOptions struct {
	Port     int
	DataDir  string
	Headless bool
}

var (
	launchOptsMu sync.RWMutex
	launchOpts   LaunchOptions
)

// SetLaunchOptions stores the active service port, data directory, and headless mode
// so opt-in login autostart registers the exact same configuration.
func SetLaunchOptions(opts LaunchOptions) {
	launchOptsMu.Lock()
	launchOpts = LaunchOptions{
		Port:     opts.Port,
		DataDir:  strings.TrimSpace(opts.DataDir),
		Headless: opts.Headless,
	}
	launchOptsMu.Unlock()
}

// GetLaunchOptions returns a copy of the active LaunchOptions.
func GetLaunchOptions() LaunchOptions {
	launchOptsMu.RLock()
	opts := launchOpts
	launchOptsMu.RUnlock()
	return opts
}

func effectivePort(port int) int {
	if port > 0 && port <= 65535 {
		return port
	}
	return DefaultServicePort
}

// Status reflects the operating system's registration, not a cached preference.
type Status struct {
	Supported bool   `json:"supported"`
	Enabled   bool   `json:"enabled"`
	OtherCopy bool   `json:"otherCopy"`
	Scope     string `json:"scope,omitempty"`
	Mechanism string `json:"mechanism,omitempty"`
	ScopeNote string `json:"scopeNote,omitempty"`
	Port      int    `json:"port,omitempty"`
	DataDir   string `json:"dataDir,omitempty"`
	Message   string `json:"message,omitempty"`
}

func commandFor(executable string) (string, error) {
	return commandForWithOptions(executable, LaunchOptions{})
}

func commandForWithOptions(executable string, opts LaunchOptions) (string, error) {
	if executable == "" || strings.ContainsAny(executable, "\"\r\n\x00") {
		return "", errors.New("无法确定应用程序路径")
	}
	if len(utf16.Encode([]rune(executable))) > 240 {
		return "", errors.New("程序路径过长，请将 kamiyadown 移至更短的路径后重试")
	}
	if opts.Port < 0 || opts.Port > 65535 {
		return "", errors.New("自启服务端口超出有效范围")
	}
	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir != "" && strings.ContainsAny(dataDir, "\"\r\n\x00") {
		return "", errors.New("数据目录路径包含不支持的控制字符或引号")
	}
	var b strings.Builder
	b.WriteByte('"')
	b.WriteString(executable)
	b.WriteString(`" --background`)
	if opts.Headless {
		b.WriteString(" --headless")
	}
	if opts.Port > 0 && opts.Port != DefaultServicePort {
		fmt.Fprintf(&b, " --port %d", opts.Port)
	}
	if dataDir != "" {
		b.WriteString(` --data-dir "`)
		b.WriteString(dataDir)
		b.WriteByte('"')
	}
	command := b.String()
	if len(utf16.Encode([]rune(command))) > 2048 {
		return "", errors.New("自启启动命令过长，请将程序或数据目录移至更短路径后重试")
	}
	return command, nil
}

type registrationStore interface {
	Read() (string, error)
	Write(string) error
	Remove() error
}

func registrationStatus(store registrationStore, command string) (Status, error) {
	opts := GetLaunchOptions()
	status := Status{
		Supported: true,
		Scope:     "user-login",
		Mechanism: "Windows HKCU Run",
		ScopeNote: "当前用户登录后在后台运行（严格按需开启，默认关闭；继承当前端口与数据目录，不安装系统级服务或计划任务）。",
		Port:      effectivePort(opts.Port),
		DataDir:   opts.DataDir,
	}
	value, err := store.Read()
	if err != nil {
		return status, err
	}
	status.Enabled = strings.EqualFold(value, command)
	status.OtherCopy = value != "" && !status.Enabled
	if status.OtherCopy {
		status.Message = "另一位置或不同端口/数据目录的 kamiyadown 已设置自启。开启后将更新为当前配置。"
	}
	return status, nil
}

func updateRegistration(store registrationStore, command string, enabled bool) (Status, error) {
	if enabled {
		if err := store.Write(command); err != nil {
			return Status{}, err
		}
	} else {
		current, err := store.Read()
		if err != nil {
			return Status{}, err
		}
		if strings.EqualFold(current, command) {
			if err := store.Remove(); err != nil {
				return Status{}, err
			}
		}
	}
	return registrationStatus(store, command)
}
