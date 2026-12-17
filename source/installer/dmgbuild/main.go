package main

import (
	"flag"
	"fmt"
	"os"

	dmg "github.com/jetbrains/go-dmg-writer"
)

func main() {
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
