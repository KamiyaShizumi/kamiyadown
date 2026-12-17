//go:build !windows && !cgo

package main

import (
	"os"
	"os/signal"
	"syscall"

	"kamiyadown/router"
)

func runTray() {
	mustInitTables()
	mustRunServer()
	if !*background {
		openBrowser(urlLocalUnix)
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	router.StopApplication()
}
