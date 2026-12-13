//go:build darwin || linux

package worker

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/state"
)

func (s Service) unit() (string, string) {
	if runtime.GOOS == "darwin" {
		return filepath.Join(s.Home, "Library", "LaunchAgents", s.name()+".plist"), s.plist()
	}
	quote := func(path string) string {
		return strconv.Quote(strings.NewReplacer("%", "%%", "$", "$$").Replace(path))
	}
	return filepath.Join(s.Home, ".config", "systemd", "user", s.name()+".service"), fmt.Sprintf(`[Unit]
Description=%s

[Service]
ExecStart=%s --config %s run
Restart=on-failure
RestartSec=10s

[Install]
WantedBy=default.target
`, s.owner(), quote(s.Binary), quote(s.File))
}

func (s Service) plist() string {
	var args bytes.Buffer
	for _, arg := range []string{s.Binary, "--config", s.File, "run"} {
		args.WriteString("<string>")
		_ = xml.EscapeText(&args, []byte(arg))
		args.WriteString("</string>")
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- %s -->
<plist version="1.0"><dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key><array>%s</array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>10</integer>
</dict></plist>
`, s.owner(), s.name(), args.String())
}

func (s Service) registered(context.Context) (bool, error) {
	path, _ := s.unit()
	_, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (s Service) manage(ctx context.Context, action string) error {
	path, want := s.unit()
	data, err := os.ReadFile(path)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if exists && !bytes.Contains(data, []byte(s.owner())) {
		return fmt.Errorf("another installation owns %s", path)
	}
	if action == "status" && string(data) != want {
		return fmt.Errorf("service missing or out of date: %s", path)
	}
	if action == "uninstall" && !exists {
		return nil
	}
	if action != "install" || string(data) == want {
		return s.schedule(ctx, action, path)
	}
	if err := state.WriteFile(path, []byte(want)); err != nil {
		return err
	}
	if err := s.schedule(ctx, action, path); err != nil {
		return errors.Join(err, s.restore(context.WithoutCancel(ctx), path, data))
	}
	return nil
}

func (s Service) schedule(ctx context.Context, action, path string) error {
	if runtime.GOOS == "darwin" {
		return s.launchd(ctx, action, path)
	}
	return s.systemd(ctx, action, path)
}

func (s Service) restore(ctx context.Context, path string, previous []byte) error {
	if previous != nil {
		if err := state.WriteFile(path, previous); err != nil {
			return err
		}
		return s.schedule(ctx, "install", path)
	}
	// Even an offline scheduler may load a leftover unit at the next login.
	if err := s.schedule(ctx, "uninstall", path); err != nil {
		if remove := os.Remove(path); !errors.Is(remove, fs.ErrNotExist) {
			return errors.Join(err, remove)
		}
		return err
	}
	return nil
}

func (s Service) call(ctx context.Context, program string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, err := s.Run(ctx, program, args...)
	return err
}

func (s Service) systemd(ctx context.Context, action, path string) error {
	name := filepath.Base(path)
	ctl := func(args ...string) error { return s.call(ctx, "systemctl", append([]string{"--user"}, args...)...) }
	switch action {
	case "status":
		if err := ctl("is-enabled", "--quiet", name); err != nil {
			return err
		}
		return ctl("is-active", "--quiet", name)
	case "uninstall":
		if err := ctl("disable", "--now", name); err != nil {
			return err
		}
		if err := os.Remove(path); err != nil {
			return err
		}
		return ctl("daemon-reload")
	default:
		if err := ctl("daemon-reload"); err != nil {
			return err
		}
		if err := ctl("enable", name); err != nil {
			return err
		}
		return ctl("restart", name)
	}
}

func (s Service) launchd(ctx context.Context, action, path string) error {
	domain := "gui/" + strconv.Itoa(os.Getuid())
	target := domain + "/" + s.name()
	err := s.call(ctx, "launchctl", "print", target)
	if action == "status" {
		return err
	}
	if err == nil {
		if err := s.call(ctx, "launchctl", "bootout", target); err != nil {
			return err
		}
	} else if !command.Exited(err) {
		return err
	}
	if action == "uninstall" {
		return os.Remove(path)
	}
	return s.call(ctx, "launchctl", "bootstrap", domain, path)
}
