package worker

import (
	"context"
	"strings"
)

func (s Service) manage(ctx context.Context, action string) error {
	literal := func(text string) string { return "'" + strings.ReplaceAll(text, "'", "''") + "'" }
	// Like Rig's timer, give the interactive user's task a console without opening a window.
	script := "$name=" + literal(s.name()) + "\n$owner=" + literal(s.owner()) + "\n$op=" + literal(action) + "\n$arguments=" + literal(`--headless "`+s.Binary+`" --config "`+s.File+`" run`) + `
$ErrorActionPreference = 'Stop'
$conhost = Join-Path $env:SystemRoot 'System32\conhost.exe'
$task = Get-ScheduledTask -TaskPath '\' -TaskName $name -ErrorAction SilentlyContinue -ErrorVariable lookup
if ($lookup -and $lookup[0].CategoryInfo.Category -ne 'ObjectNotFound') { throw $lookup[0] }
if ($task -and $task.Description -ne $owner) { throw "Another installation owns task $name" }
if ($op -eq 'status') {
  if (!$task -or $task.State -ne 'Running' -or $task.Actions.Execute -ne $conhost -or $task.Actions.Arguments -cne $arguments) { exit 1 }
  exit 0
}
if ($task) { Stop-ScheduledTask -InputObject $task }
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
	return s.call(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
}
