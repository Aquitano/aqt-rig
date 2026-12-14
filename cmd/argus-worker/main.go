// Command argus-worker runs the optional Argus machine service.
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
	"runtime"
	"runtime/debug"
	"syscall"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/worker"
)

var version = "dev"

func main() {
	// The worker's live heap stays under 1 MiB and its jobs run as separate processes. By default Go lets the
	// heap reach 4 MiB between collections and gives each processor its own partly used memory.
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(25)
	}
	if os.Getenv("GOMAXPROCS") == "" && runtime.GOMAXPROCS(0) > 2 {
		runtime.GOMAXPROCS(2)
	}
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
		fmt.Fprintln(stderr, "Usage: argus-worker [flags] run|check|service install|status|uninstall")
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
	binary, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "locate worker: %v\n", err)
		return 1
	}
	switch {
	case flags.NArg() == 1 && flags.Arg(0) == "run":
		err = worker.Run(ctx, config, home, version, binary, run)
	case flags.NArg() == 1 && flags.Arg(0) == "check":
		err = worker.Check(config, home)
	case flags.NArg() == 2 && flags.Arg(0) == "service":
		err = service(ctx, worker.Service{File: config, Home: home, Binary: binary, Run: run}, flags.Arg(1))
	default:
		flags.Usage()
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if flags.Arg(flags.NArg()-1) != "run" {
		fmt.Fprintf(out, "argus-worker %s: %s OK (%s)\n", version, flags.Arg(flags.NArg()-1), config)
	}
	return 0
}

func service(ctx context.Context, svc worker.Service, action string) error {
	if runtime.GOOS == "windows" && action == "run" {
		// Task Scheduler can stop conhost without stopping its child.
		host, err := os.FindProcess(os.Getppid())
		if err != nil {
			return fmt.Errorf("open task host: %w", err)
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go func() {
			_, _ = host.Wait()
			cancel()
		}()
		return worker.Run(ctx, svc.File, svc.Home, version, svc.Binary, svc.Run)
	}
	return svc.Manage(ctx, worker.Action(action))
}
