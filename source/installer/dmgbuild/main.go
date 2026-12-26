package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"

	dmg "github.com/jetbrains/go-dmg-writer"
)

func main() {
	if runtime.GOOS == "windows" {
		fmt.Fprintln(os.Stderr, "DMG finalization requires a POSIX host with real executable permissions.")
		os.Exit(1)
	}
	src := flag.String("src", "", "source directory")
	out := flag.String("out", "", "output dmg path")
	vol := flag.String("vol", "kamiyadown Setup", "volume name")
	flag.Parse()

	if *src == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "usage: dmgbuild -src <dir> -out <file.dmg> [-vol <name>]")
		os.Exit(2)
	}
	d := &dmg.DMG{VolumeName: *vol, OwnerID: dmg.OwnerIDUnset, GroupID: dmg.OwnerIDUnset}
	if err := d.Create(*src, *out, dmg.ModeReadOnlyCompressed); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
