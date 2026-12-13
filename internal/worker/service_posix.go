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

func (s Service) definition() (string, string) {
	if runtime.GOOS == "darwin" {
		return filepath.Join(s.Home, "Library", "LaunchAgents", serviceName+".plist"), s.plist()
	}
	quote := func(path string) string {
		return strconv.Quote(strings.NewReplacer("%", "%%", "$", "$$").Replace(path))
	}
	return filepath.Join(s.Home, ".config", "systemd", "user", serviceName+".service"), fmt.Sprintf(`[Unit]
Description=Argus worker

[Service]
ExecStart=%s --config %s run
Restart=always
RestartSec=5s

[Install]
WantedBy=default.target
`, quote(s.installed()), quote(s.File))
}

func (s Service) plist() string {
	var args bytes.Buffer
	for _, arg := range []string{s.installed(), "--config", s.File, "run"} {
		args.WriteString("<string>")
		_ = xml.EscapeText(&args, []byte(arg))
		args.WriteString("</string>")
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key><array>%s</array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>10</integer>
</dict></plist>
`, serviceName, args.String())
}

func (s Service) status(ctx context.Context) error {
	path, want := s.definition()
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if string(data) != want {
		return fmt.Errorf("service missing or out of date: %s", path)
	}
	if runtime.GOOS == "darwin" {
		return s.call(ctx, "launchctl", "print", s.target())
	}
	if err := s.systemctl(ctx, "is-enabled", "--quiet", serviceName); err != nil {
		return err
	}
	return s.systemctl(ctx, "is-active", "--quiet", serviceName)
}

func (s Service) install(ctx context.Context) error {
	update, err := s.update()
	if err != nil {
		return err
	}
	if update != nil {
		if err := s.stage(update); err != nil {
			return err
		}
		if err := s.place(); err != nil {
			return err
		}
	}
	path, want := s.definition()
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	first := err != nil
	changed := string(data) != want
	if changed {
		if err := state.WriteFile(path, []byte(want)); err != nil {
			return fmt.Errorf("write %s: %w", path, err)
		}
	}
	if runtime.GOOS == "darwin" {
		err = s.bootstrap(ctx, path, changed)
	} else {
		err = s.enable(ctx, changed)
	}
	if err != nil && first {
		// Rig records no undo for a failed first install, and a definition left behind starts a
		// worker at the next login.
		_ = s.uninstall(context.WithoutCancel(ctx))
		_ = os.Remove(path)
	}
	return err
}

func (s Service) uninstall(ctx context.Context) error {
	path, _ := s.definition()
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("inspect %s: %w", path, err)
	}
	if runtime.GOOS == "darwin" {
		if err := s.bootout(ctx); err != nil {
			return err
		}
		return os.Remove(path)
	}
	if err := s.systemctl(ctx, "disable", "--now", serviceName); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return s.systemctl(ctx, "daemon-reload")
}

func (s Service) call(ctx context.Context, program string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, err := s.Run(ctx, program, args...)
	return err
}

func (s Service) systemctl(ctx context.Context, args ...string) error {
	return s.call(ctx, "systemctl", append([]string{"--user"}, args...)...)
}

// enable leaves an active service with an unchanged unit running: its worker restarts itself
// when it sees the installed file replaced.
func (s Service) enable(ctx context.Context, changed bool) error {
	calls := [][]string{{"enable", "--now", serviceName}}
	if changed {
		calls = [][]string{{"daemon-reload"}, {"enable", serviceName}, {"restart", serviceName}}
	}
	for _, args := range calls {
		if err := s.systemctl(ctx, args...); err != nil {
			return err
		}
	}
	return nil
}

func (s Service) domain() string {
	return "gui/" + strconv.Itoa(os.Getuid())
}

func (s Service) target() string {
	return s.domain() + "/" + serviceName
}

func (s Service) bootstrap(ctx context.Context, path string, changed bool) error {
	loaded, err := s.loaded(ctx)
	if err != nil || (loaded && !changed) {
		return err
	}
	if loaded {
		if err := s.call(ctx, "launchctl", "bootout", s.target()); err != nil {
			return err
		}
	}
	return s.call(ctx, "launchctl", "bootstrap", s.domain(), path)
}

func (s Service) bootout(ctx context.Context) error {
	loaded, err := s.loaded(ctx)
	if err != nil || !loaded {
		return err
	}
	return s.call(ctx, "launchctl", "bootout", s.target())
}

func (s Service) loaded(ctx context.Context) (bool, error) {
	err := s.call(ctx, "launchctl", "print", s.target())
	if command.Exited(err) {
		return false, nil
	}
	return err == nil, err
}
