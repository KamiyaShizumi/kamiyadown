//go:build windows || (darwin && cgo) || (linux && cgo)

package main

import (
	"fmt"
	"log"
	"runtime"

	"kamiyadown/router"
	"github.com/getlantern/systray"
)

func runTray() {
	systray.Run(onReady, router.StopApplication)
}

func onReady() {
	setIcon()
	setTitle()
	setMenuItem()
	mustInitTables()
	mustRunServer()
	if !*background {
		openBrowser(urlLocalUnix)
	}
	select {}
}

func setIcon() {
	var path string
	if runtime.GOOS == "windows" {
		path = "static/favicon.ico"
	} else {
		path = "static/favicon-32x32.png"
	}
	systray.SetIcon(mustReadFile(path))
}

func setTitle() {
	title := "kamiyadown"
	tooltip := fmt.Sprintf("%s %s · %s (port:%d)", title, VERSION, AUTHOR, *port)
	systray.SetTooltip(tooltip)
}

func setMenuItem() {
	openBrowserItemText := "打开主界面"
	openBrowserItem := systray.AddMenuItem(openBrowserItemText, openBrowserItemText)
	go func() {
		for {
			<-openBrowserItem.ClickedCh
			openBrowser(urlLocalUnix)
		}
	}()

	aboutItemText := "关于 " + AUTHOR
	aboutItem := systray.AddMenuItem(aboutItemText, aboutItemText)
	go func() {
		for {
			<-aboutItem.ClickedCh
			openBrowser("https://github.com/KamiyaShizumi")
		}
	}()

	exitItemText := "退出应用"
	exitItem := systray.AddMenuItem(exitItemText, exitItemText)
	go func() {
		for {
			<-exitItem.ClickedCh
			log.Printf("kamiyadown has exited.")
			systray.Quit()
		}
	}()
}
