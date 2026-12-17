package util

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// ShowStartupError provides feedback for a GUI executable with no console.
func ShowStartupError(message string) {
	title, _ := windows.UTF16PtrFromString("kamiyadown 无法启动")
	text, _ := windows.UTF16PtrFromString(message)
	windows.NewLazySystemDLL("user32.dll").NewProc("MessageBoxW").Call(
		0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), 0x10,
	)
}
