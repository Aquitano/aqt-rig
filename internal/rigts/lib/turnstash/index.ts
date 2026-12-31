import { download, exists, shell, type Machine, type Secret, type Var } from "aqt-rig";
import { release } from "./release.ts";

export interface TurnstashOptions {
  /** An API token of TurnStash with the read scope. With it coding agents get the skill, and the turnstash command can search. */
  readonly readToken?: Secret<string> | Var<string>;
}

const { version, url, sha256 } = release;
const folder = "~/.local/share/turnstash";

// As an argument, a token shows in the process list. An assignment to process.argv does not.
const launcher = String.raw`import { readFileSync } from "node:fs";
import { homedir } from "node:os";
import { dirname, join } from "node:path";
import { pathToFileURL } from "node:url";

const { argv, env, execPath } = process;
argv[1] = join(dirname(execPath), "turnstash.js");
try {
  env.TURNSTASH_READ_TOKEN ||= readFileSync(join(homedir(), ".config/aqt-turnstash/read-token"), "utf8").trim();
} catch {}
if (argv.length === 3 && argv[2] === "connect") {
  const pasted = prompt("Paste the command that TurnStash shows:") ?? "";
  argv.push(...pasted.trim().split(/\s+/).slice(2));
}
await import(pathToFileURL(argv[1]).href);
`;

/**
 * Installs the TurnStash CLI and sends this machine's coding sessions to your TurnStash server every 15 minutes. Once per
 * machine you connect it, with turnstash connect.
 */
export function turnstash(m: Machine, { readToken }: TurnstashOptions = {}): void {
  m.text(`${folder}/run.js`, launcher);
  if (m.os === "windows") {
    m.text("~/.local/bin/turnstash.cmd", `@"%~dp0..\\share\\turnstash\\${version}\\bun.exe" "%~dp0..\\share\\turnstash\\run.js" %*\r\n`);
    // PowerShell takes this one first. Through the .cmd it would garble an argument that holds a quote.
    m.text("~/.local/bin/turnstash.ps1", `& "$PSScriptRoot/../share/turnstash/${version}/bun.exe" "$PSScriptRoot/../share/turnstash/run.js" @args\nexit $LASTEXITCODE\n`);
    // Git Bash would turn an argument such as /api/health into a Windows path.
    m.text("~/.local/bin/turnstash", `#!/bin/sh
share=$(cygpath -m ~/.local/share/turnstash)
MSYS2_ARG_CONV_EXCL='*' exec "$share/${version}/bun.exe" "$share/run.js" "$@"
`);
  } else {
    m.text("~/.local/bin/turnstash", `#!/bin/sh
share="$HOME/.local/share/turnstash"
exec "$share/${version}/bun" "$share/run.js" "$@"
`);
  }
  if (readToken) {
    m.text("~/.config/aqt-turnstash/read-token", readToken);
    m.link("~/.claude/skills/turnstash", "lib/turnstash/skill");
    m.link("~/.agents/skills/turnstash", "lib/turnstash/skill");
  }

  m.tool("turnstash-bun", { command: "bun", install: { mise: "bun", brew: "oven-sh/bun/bun", winget: "Oven-sh.Bun" } });
  // download() never replaces a file, so each release has its own folder.
  const cli = download({ url, sha256, target: `${folder}/${version}/turnstash.js` });
  m.step("turnstash-download", { check: cli, run: cli });

  const installed = `"$HOME/.local/share/turnstash/${version}`;
  const bun = `${installed}/${m.os === "windows" ? "bun.exe" : "bun"}"`;
  // The schedule names Bun by its full path, which goes when a package manager upgrades Bun. So it gets a copy.
  m.step("turnstash-install", {
    check: shell`[ -x ${bun} ] && [ -x "$HOME/.local/bin/turnstash" ]`,
    run: shell`set -eu
cp "$(bun -p process.execPath)" ${bun}.part
mv ${bun}.part ${bun}
chmod +x "$HOME/.local/bin/turnstash"`,
    undo: shell`rm -rf "$HOME/.local/share/turnstash/"*/`,
  });

  const connection = `"$HOME/${m.os === "windows" ? "AppData/Roaming" : ".config"}/aqt-turnstash/config.json"`;
  const scheduled = {
    linux: "systemctl --user is-enabled --quiet turnstash.timer && systemctl --user is-active --quiet turnstash.timer",
    mac: 'launchctl print "gui/$(id -u)/me.aquitano.turnstash" >/dev/null',
    windows: "task=$(MSYS2_ARG_CONV_EXCL='*' schtasks /Query /TN aqt-turnstash /XML) && ! grep -q '<Enabled>false' <<< \"$task\"",
  }[m.os];
  // turnstash writes what the scheduler runs into config.json.schedule.js.
  m.step("turnstash-sync", {
    check: shell`[ -f ${connection} ] &&
grep -Eq 'turnstash[\\/]+${version}[\\/]+turnstash' ${connection}.schedule.js &&
${scheduled}`,
    run: shell`set -eu
if [ ! -f ${connection} ]; then
  echo 'This machine is not connected. In TurnStash, open Settings > Machines > Enrol machine. Then run "turnstash connect" here and paste the command that TurnStash shows. The next aqt-rig sync or apply starts the schedule.' >&2
  exit 1
fi
${bun} ${installed}/turnstash.js" schedule install --every 15m
cd "$HOME/.local/share/turnstash"
for old in */; do [ "$old" = ${version}/ ] || rm -rf "$old" || :; done`,
    undo: shell`${bun} ${installed}/turnstash.js" schedule uninstall`,
  });
}
