package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/gofrs/flock"
)

func (s Service) registered(ctx context.Context) (bool, error) {
	name, err := s.task(ctx, "registered", "")
	return name != "", err
}

func (s Service) manage(ctx context.Context, action string) error {
	arguments := `--headless "` + s.Binary + `" --config "` + s.File + `" service run`
	if action == "status" {
		_, err := s.task(ctx, action, arguments)
		return err
	}
	previous, err := s.stopTask(ctx)
	if err != nil {
		return err
	}
	_, err = s.task(ctx, action, arguments)
	if action == "uninstall" {
		return err
	}
	if err == nil {
		err = s.waitStarted(ctx)
	}
	if err != nil {
		return errors.Join(err, s.restore(context.WithoutCancel(ctx), previous))
	}
	return nil
}

func (s Service) restore(ctx context.Context, previous string) error {
	if _, err := s.stopTask(ctx); err != nil {
		return err
	}
	if previous == "" {
		_, err := s.task(ctx, "uninstall", "")
		return err
	}
	_, err := s.task(ctx, "install", previous)
	return err
}

func (s Service) stopTask(ctx context.Context) (string, error) {
	previous, err := s.task(ctx, "stop", "")
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	held := flock.New(s.File + ".lock")
	if ok, err := held.TryLockContext(ctx, 100*time.Millisecond); err != nil || !ok {
		return "", fmt.Errorf("wait for the previous worker to exit: %w", err)
	}
	defer func() { _ = held.Unlock() }()
	if err := os.Remove(s.File + ".running"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("clear the previous worker version: %w", err)
	}
	return previous, nil
}

func (s Service) waitStarted(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		err := s.running()
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for the scheduled worker to start: %w", errors.Join(ctx.Err(), err))
		case <-tick.C:
		}
	}
}

func (s Service) task(ctx context.Context, action, arguments string) (string, error) {
	literal := func(text string) string { return "'" + strings.ReplaceAll(text, "'", "''") + "'" }
	// Like Rig's timer, give the interactive user's task a console without opening a window.
	script := "$name=" + literal(s.name()) + "\n$owner=" + literal(s.owner()) + "\n$op=" + literal(action) + "\n$arguments=" + literal(arguments) + `
$ErrorActionPreference = 'Stop'
$conhost = Join-Path $env:SystemRoot 'System32\conhost.exe'
$task = Get-ScheduledTask -TaskPath '\' -TaskName $name -ErrorAction SilentlyContinue -ErrorVariable lookup
if ($lookup -and $lookup[0].CategoryInfo.Category -ne 'ObjectNotFound') { throw $lookup[0] }
if ($task -and $task.Description -ne $owner) { throw "Another installation owns task $name" }
if ($op -eq 'registered') {
  if ($task) { $task.TaskName }
  exit 0
}
if ($op -eq 'status') {
  if (!$task -or $task.State -ne 'Running' -or $task.Actions.Execute -ne $conhost -or $task.Actions.Arguments -cne $arguments) { exit 1 }
  exit 0
}
if ($op -eq 'stop') {
  if ($task) {
    [Console]::OutputEncoding = [System.Text.Encoding]::UTF8
    [Console]::Write($task.Actions.Arguments)
    Stop-ScheduledTask -InputObject $task
  }
  exit 0
}
if ($op -eq 'uninstall') {
  if ($task) { Unregister-ScheduledTask -InputObject $task -Confirm:$false }
  exit 0
}
$user = [System.Security.Principal.WindowsIdentity]::GetCurrent().Name
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $user
$principal = New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive -RunLevel Limited
$settings = New-ScheduledTaskSettingsSet -ExecutionTimeLimit ([TimeSpan]::Zero) -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
$start = New-ScheduledTaskAction -Execute $conhost -Argument $arguments
Register-ScheduledTask -TaskName $name -Description $owner -Principal $principal -Trigger $trigger -Settings $settings -Action $start -Force:([bool]$task) | Out-Null
Start-ScheduledTask -TaskPath '\' -TaskName $name
`
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := s.Run(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	return strings.TrimSpace(string(out)), err
}
