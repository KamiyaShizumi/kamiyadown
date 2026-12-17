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
	return commandFor(executable)
}
func Get() (Status, error) {
	command, err := expectedCommand()
	if err != nil {
		return Status{Supported: true}, err
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return Status{Supported: true}, nil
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
