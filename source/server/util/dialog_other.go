//go:build !windows

package util

import "log"

func ShowStartupError(message string) { log.Print(message) }
