import { pwsh, shell, type Machine } from "aqt-rig";

export function turnstash(m: Machine, { everyMinutes = 15 } = {}) {
  if (!Number.isInteger(everyMinutes) || everyMinutes < 1) {
    throw new Error("Turnstash needs a positive whole number of minutes");
  }
  const env = { INTERVAL: everyMinutes };
  // An unenrolled CLI prints a hint on stderr and exits successfully with empty stdout.
  if (m.os === "windows") {
    m.step("turnstash", {
      env,
      check: pwsh`
        $dir = if ($env:TURNSTASH_CONFIG_DIR) { $env:TURNSTASH_CONFIG_DIR } else { Join-Path $env:APPDATA "aqt-turnstash" }
        if (!(Get-Command turnstash -ErrorAction SilentlyContinue) -or !(Test-Path "$dir\config.json.schedule.js") -or !(Test-Path "$dir\config.json")) { exit 1 }
        $task = Get-ScheduledTask -TaskName aqt-turnstash -TaskPath "\" -ErrorAction SilentlyContinue
        if (!$task -or $task.State -eq "Disabled") { exit 1 }
        $duration = [Xml.XmlConvert]::ToTimeSpan($task.Triggers[0].Repetition.Interval)
        if ($duration.TotalMinutes -ne [int]$env:INTERVAL) { exit 1 }
      `,
      run: pwsh`
        $status = turnstash status
        if ($LASTEXITCODE -ne 0 -or !$status) { throw "Connect this machine in Turnstash first" }
        turnstash schedule install --every "$($env:INTERVAL)m"
        exit $LASTEXITCODE
      `,
      undo: pwsh`turnstash schedule uninstall
        exit $LASTEXITCODE`,
    });
    return;
  }
  const files = `
    command -v turnstash >/dev/null || exit 1
    config="\${XDG_CONFIG_HOME:-$HOME/.config}"
    dir="\${TURNSTASH_CONFIG_DIR:-$config/aqt-turnstash}"
    test -f "$dir/config.json" && test -f "$dir/config.json.schedule.js" || exit 1
  `;
  const check =
    m.os === "mac"
      ? shell`${files}
        file="$HOME/Library/LaunchAgents/me.aquitano.turnstash.plist"
        test "$(plutil -extract StartInterval raw -o - "$file")" = "$((INTERVAL * 60))" &&
          launchctl print "gui/$(id -u)/me.aquitano.turnstash" >/dev/null`
      : shell`${files}
        grep -Fqx "OnUnitActiveSec=\${INTERVAL}min" "$config/systemd/user/turnstash.timer" &&
          systemctl --user is-enabled --quiet turnstash.timer &&
          systemctl --user is-active --quiet turnstash.timer`;
  m.step("turnstash", {
    env,
    check,
    run: shell`
      status=$(turnstash status) && test -n "$status" || { echo "Connect this machine in Turnstash first" >&2; exit 1; }
      turnstash schedule install --every "\${INTERVAL}m"`,
    undo: shell`turnstash schedule uninstall`,
  });
}
