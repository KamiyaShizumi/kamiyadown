package main

import (
	"kamiyadown/cli"
	"os"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], cli.DefaultEnv()))
}
