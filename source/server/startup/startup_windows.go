package startup

import (
	"errors"
	"os"

	"golang.org/x/sys/windows/registry"
)

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
const valueName = "kamiyadown"

type windowsStore struct{ key registry.Key }

func (store windowsStore) Read() (string, error) {
	value, _, err := store.key.GetStringValue(valueName)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	return value, err
}
func (store windowsStore) Write(command string) error {
	return store.key.SetStringValue(valueName, command)
}
func (store windowsStore) Remove() error {
	err := store.key.DeleteValue(valueName)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return err
}
func expectedCommand() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	return commandForDesktop(executable, os.Getenv("KAMIYADOWN_DESKTOP_LAUNCHER"), GetLaunchOptions())
}
func Get() (Status, error) {
	opts := GetLaunchOptions()
	command, err := expectedCommand()
	if err != nil {
		return Status{Supported: true, Port: effectivePort(opts.Port), DataDir: opts.DataDir}, err
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return Status{
			Supported: true,
			Scope:     "user-login",
			Mechanism: "Windows HKCU Run",
			ScopeNote: "当前用户登录后在后台运行（严格按需开启，默认关闭；继承当前端口与数据目录，不安装系统级服务或计划任务）。",
			Port:      effectivePort(opts.Port),
			DataDir:   opts.DataDir,
		}, nil
	}
	if err != nil {
		return Status{Supported: true}, err
	}
	defer key.Close()
	return registrationStatus(windowsStore{key}, command)
}
func Set(enabled bool) (Status, error) {
	command, err := expectedCommand()
	if err != nil {
		return Status{}, err
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return Status{}, err
	}
	defer key.Close()
	return updateRegistration(windowsStore{key}, command, enabled)
}
