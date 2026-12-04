package main

import (
	"context"
	"os"

	"github.com/Aquitano/aqt-rig/internal/cli"
)

// GoReleaser sets these when it builds a release.
var (
	version string
	commit  string
	date    string
)

func main() {
	os.Exit(cli.Run(context.Background(), os.Args[1:], cli.Terminal(cli.Version(cli.Build{Version: version, Commit: commit, Date: date}))))
}
