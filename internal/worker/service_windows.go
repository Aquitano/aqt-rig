package worker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/lock"
)

func (s Service) status(ctx context.Context) error {
	return s.task(ctx, `if (!$task -or $task.State -ne 'Running' -or $task.Actions.Execute -ne $conhost -or $task.Actions.Arguments -cne $arguments) { exit 1 }`)
}

// install stops a running worker before it replaces the installed file, because Windows cannot
// replace a running executable. Its jobs end with it.
func (s Service) install(ctx context.Context) (err error) {
	update, err := s.update()
	if err != nil {
		return err
	}
	if update == nil && s.status(ctx) == nil {
		return nil
	}
	registered, err := s.registered(ctx)
	if err != nil {
		return err
	}
	if !registered {
		// Rig records no undo for a failed first install, and a task left behind starts a worker
		// at the next logon.
		defer func() {
			if err != nil {
				_ = s.uninstall(context.WithoutCancel(ctx))
			}
		}()
	}
	if err := s.task(ctx, `if ($task) { Stop-ScheduledTask -InputObject $task }`); err != nil {
		return fmt.Errorf("stop the scheduled task: %w", err)
	}
	// A cancelled job still reports its result, with retries, before the worker exits.
	if err := poll(ctx, 2*time.Minute, "wait for the previous worker to exit", s.exited); err != nil {
		return err
	}
	if update != nil {
		if err := s.stage(update); err != nil {
			return err
		}
		if err := poll(ctx, 30*time.Second, "replace the installed worker", s.place); err != nil {
			return err
		}
	}
	if err := s.task(ctx, `$user = [System.Security.Principal.WindowsIdentity]::GetCurrent().Name
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $user
$principal = New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive -RunLevel Limited
$settings = New-ScheduledTaskSettingsSet -ExecutionTimeLimit ([TimeSpan]::Zero) -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
$start = New-ScheduledTaskAction -Execute $conhost -Argument $arguments
Register-ScheduledTask -TaskName $name -Principal $principal -Trigger $trigger -Settings $settings -Action $start -Force:([bool]$task) | Out-Null
Start-ScheduledTask -TaskPath '\' -TaskName $name`); err != nil {
		return fmt.Errorf("register the scheduled task: %w", err)
	}
	return poll(ctx, 30*time.Second, "wait for the scheduled worker to start", s.started)
}

func (s Service) uninstall(ctx context.Context) error {
	if err := s.task(ctx, `if ($task) {
  Stop-ScheduledTask -InputObject $task
  Unregister-ScheduledTask -InputObject $task -Confirm:$false
}`); err != nil {
		return fmt.Errorf("unregister the scheduled task: %w", err)
	}
	return nil
}

func (s Service) registered(ctx context.Context) (bool, error) {
	err := s.task(ctx, `if (!$task) { exit 2 }`)
	var exit *command.Error
	if errors.As(err, &exit) && exit.Code == 2 {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("look up the scheduled task: %w", err)
	}
	return true, nil
}

func (s Service) exited() error {
	held, err := lock.Take(s.File + ".lock")
	if err != nil {
		return err
	}
	return held.Release()
}

func (s Service) started() error {
	held, err := lock.Take(s.File + ".lock")
	if errors.Is(err, lock.ErrHeld) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.Join(errors.New("the worker is not running"), held.Release())
}

func poll(ctx context.Context, limit time.Duration, what string, try func() error) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		err := try()
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s: %w", what, errors.Join(ctx.Err(), err))
		case <-tick.C:
		}
	}
}

func (s Service) task(ctx context.Context, script string) error {
	literal := func(text string) string { return "'" + strings.ReplaceAll(text, "'", "''") + "'" }
	arguments := `--headless "` + s.installed() + `" --config "` + s.File + `" service run`
	// Like Rig's timer, give the interactive user's task a console without opening a window.
	script = "$name=" + literal(serviceName) + "\n$arguments=" + literal(arguments) + `
$ErrorActionPreference = 'Stop'
$conhost = Join-Path $env:SystemRoot 'System32\conhost.exe'
$task = Get-ScheduledTask -TaskPath '\' -TaskName $name -ErrorAction SilentlyContinue -ErrorVariable lookup
if ($lookup -and $lookup[0].CategoryInfo.Category -ne 'ObjectNotFound') { throw $lookup[0] }
` + script + "\n"
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, err := s.Run(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	return err
}
