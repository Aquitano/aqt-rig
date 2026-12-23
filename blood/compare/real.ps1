# What the stories cannot show: a task of the real Task Scheduler, under a name of its own and removed
# again, and links made by an account that is no administrator.
param([Parameter(Mandatory)] [string] $Program)
$ErrorActionPreference = 'Stop'
$program = (Resolve-Path $Program).Path
$root = Join-Path $env:PUBLIC "aqt-rig-real-$PID"
$repo = "$root\repo"
$failed = 0
function Check($what, $holds, $said) {
    Write-Host "$(if ($holds) { 'ok   ' } else { 'WRONG' }) $what"
    if (-not $holds) { $script:failed++; Write-Host ($said | Out-String) }
}
function Rig($body) { Set-Content "$repo\rig.ts" "import { profile, rig } from `"aqt-rig`"`nexport default rig({ profiles: { main: profile(`"windows`", (m) => { $body }) }, default: { windows: `"main`" } })" }
New-Item -ItemType Directory "$root\home", "$repo\folder" | Out-Null
Copy-Item $program "$root\aqt-rig.exe"
Set-Content "$repo\rig.yaml" ''; Set-Content "$repo\file" 'hi'; Set-Content "$repo\folder\in" 'hi'

git -C $repo init -q -b main
$env:AQT_RIG_TIMER_NAME = "aqt-rig-check-$PID"
Rig 'm.text("~/.a", "x")'
git -C $repo add -A
git -C $repo -c user.name=me -c user.email=me@example.test commit -qm first
$run = @('--home', "$root\home", '--repo', $repo)
try {
    $said = & "$root\aqt-rig.exe" timer on --json @run 2>&1
    Check 'timer on makes a task' ($LASTEXITCODE -eq 0 -and ($said -join '') -match '"state": ?"on"') $said
    $task = @(Get-ScheduledTask -TaskName "$env:AQT_RIG_TIMER_NAME-sync*")
    Check 'the task is there and hourly' ($task.Count -eq 1 -and $task[0].Triggers[0].Repetition.Interval -eq 'PT60M' -or $task[0].Triggers[0].Repetition.Interval -eq 'PT1H') $task
    # Runs the line of the task itself, since nobody is logged in here for the scheduler to run it as.
    $line = $task[0].Actions[0]
    Start-Process $line.Execute $line.Arguments -Wait
    Check 'the line of the task syncs' (Test-Path "$root\home\.a") $line.Arguments
    $said = & "$root\aqt-rig.exe" timer off @run 2>&1
    Check 'timer off removes it' ($LASTEXITCODE -eq 0 -and -not (Get-ScheduledTask -TaskName "$env:AQT_RIG_TIMER_NAME-sync*" -ErrorAction SilentlyContinue)) $said
} finally { Get-ScheduledTask -TaskName "$env:AQT_RIG_TIMER_NAME-sync*" -ErrorAction SilentlyContinue | Unregister-ScheduledTask -Confirm:$false }

# Developer Mode lets every account make symbolic links, and the runner has it on.
$mode = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\AppModelUnlock'
$before = (Get-ItemProperty $mode -ErrorAction SilentlyContinue).AllowDevelopmentWithoutDevLicense
$secret = ConvertTo-SecureString "Aa1!$([guid]::NewGuid())" -AsPlainText -Force
New-LocalUser "rig$PID" -Password $secret | Out-Null
try {
    if (-not (Test-Path $mode)) { New-Item $mode | Out-Null }
    if ($before) { Set-ItemProperty $mode AllowDevelopmentWithoutDevLicense 0 }
    Rig 'm.link("~/.folder", "folder"); m.link("~/.file", "file")'
    icacls $root /grant "rig${PID}:(OI)(CI)F" /T /Q | Out-Null
    $login = [pscredential]::new("rig$PID", $secret)
    $apply = { Start-Process "$root\aqt-rig.exe" (@('apply') + $run) -Credential $login -WorkingDirectory $root -LoadUserProfile -Wait -RedirectStandardOutput "$root\out" -RedirectStandardError "$root\err"; Get-Content "$root\out", "$root\err" }
    $said = & $apply
    Check 'a plain account links a folder' ((Get-Item "$root\home\.folder" -Force -ErrorAction SilentlyContinue).LinkType -eq 'Junction' -and (Get-Content "$root\home\.folder\in") -eq 'hi') $said
    Check 'and hears why it gets no file link' (($said -join ' ') -match 'Developer Mode' -and -not (Test-Path "$root\home\.file")) $said
    Set-ItemProperty $mode AllowDevelopmentWithoutDevLicense 1
    $said = & $apply
    Check 'with Developer Mode it links the file too' ((Get-Item "$root\home\.file" -Force -ErrorAction SilentlyContinue).LinkType -eq 'SymbolicLink') $said
} finally {
    Set-ItemProperty $mode AllowDevelopmentWithoutDevLicense ([int] $before)
    Remove-LocalUser "rig$PID"
}
exit $failed
