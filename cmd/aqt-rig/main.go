package main

import (
	"os"

	"github.com/Aquitano/aqt-rig/internal/cli"
)

var version = "dev"

func main() {
	os.Exit(cli.Run(os.Args[1:], cli.Terminal(version)))
}
