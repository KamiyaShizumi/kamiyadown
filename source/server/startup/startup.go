package startup

import (
	"errors"
	"strings"
	"unicode/utf16"
)

// Status reflects the operating system's registration, not a cached preference.
type Status struct {
	Supported bool   `json:"supported"`
	Enabled   bool   `json:"enabled"`
	OtherCopy bool   `json:"otherCopy"`
	Message   string `json:"message,omitempty"`
}

func commandFor(executable string) (string, error) {
	if executable == "" || strings.ContainsAny(executable, "\"\r\n\x00") {
		return "", errors.New("无法确定应用程序路径")
	}
	command := "\"" + executable + "\" --background"
	if len(utf16.Encode([]rune(command))) > 260 {
		return "", errors.New("程序路径过长，请将 kamiyadown 移至更短的路径后重试")
	}
	return command, nil
}

type registrationStore interface {
	Read() (string, error)
	Write(string) error
	Remove() error
}

func registrationStatus(store registrationStore, command string) (Status, error) {
	status := Status{Supported: true}
	value, err := store.Read()
	if err != nil {
		return status, err
	}
	status.Enabled = strings.EqualFold(value, command)
	status.OtherCopy = value != "" && !status.Enabled
	if status.OtherCopy {
		status.Message = "另一位置的 kamiyadown 已设置自启。开启后将改为当前版本。"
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
