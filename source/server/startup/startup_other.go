//go:build !windows && !darwin

package startup

import "errors"

func Get() (Status, error) {
	return Status{Message: "开机自启目前仅支持 Windows 与 macOS"}, nil
}

func Set(bool) (Status, error) {
	return Status{}, errors.New("开机自启目前仅支持 Windows 与 macOS")
}
