// Command argus-worker reports machine readings and runs named Argus jobs.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/worker"
)

var version = "dev"

func main() {
	os.Exit(cli(os.Args[1:], os.Stdout, os.Stderr))
}

func cli(args []string, out, stderr io.Writer) int {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	flags := flag.NewFlagSet("argus-worker", flag.ContinueOnError)
	flags.SetOutput(stderr)
	file := flags.String("config", filepath.Join(home, ".config", "argus", "worker.json"), "path to worker.json")
	showVersion := flags.Bool("version", false, "show the worker version")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "Usage: argus-worker [flags] run|check")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *showVersion {
		fmt.Fprintln(out, version)
		return 0
	}
	config, err := filepath.Abs(*file)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return dispatch(flags, home, config, out, stderr)
}

func dispatch(flags *flag.FlagSet, home, config string, out, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := os.Setenv("PATH", command.ToolPath(home, os.Getenv)); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	run := command.Real(home, os.Getenv, os.Environ())
	var err error
	switch {
	case flags.NArg() == 1 && flags.Arg(0) == "run":
		err = worker.Run(ctx, config, home, version, run)
	case flags.NArg() == 1 && flags.Arg(0) == "check":
		err = worker.Check(config, home)
	default:
		flags.Usage()
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if flags.Arg(0) == "check" {
		fmt.Fprintf(out, "argus-worker %s: check OK (%s)\n", version, config)
	}
	return 0
}
