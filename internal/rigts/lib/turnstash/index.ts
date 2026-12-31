import { download, shell, type Machine, type Secret, type Var } from "aqt-rig";
import { release } from "./release.ts";

export interface TurnstashOptions {
  /** An API token of TurnStash with the read scope. With it coding agents get the skill, and the turnstash command can search. */
  readonly readToken?: Secret<string> | Var<string>;
}

/**
 * Installs the TurnStash CLI and sends this machine's coding sessions to your TurnStash server every 15 minutes. Once per
 * machine you connect it, with turnstash connect.
 */
export function turnstash(m: Machine, { readToken }: TurnstashOptions = {}): void {
  if (!release) throw new Error("turnstash(): this copy names no TurnStash release to install; aqt-rig module update turnstash brings one once aqt-rig ships it");
  const { version, sha256 } = release;
  const [os, file, config] = ({
    linux: ["linux", "turnstash", "~/.config"],
    mac: ["darwin", "turnstash", "~/.config"],
    windows: ["windows", "turnstash.exe", "~/AppData/Roaming"],
  } as const)[m.os];

  if (readToken) {
    m.text(`${config}/aqt-turnstash/read-token`, readToken);
    m.link("~/.claude/skills/turnstash", "lib/turnstash/skill");
    m.link("~/.agents/skills/turnstash", "lib/turnstash/skill");
  }

  // download() never replaces a file, so each release has its own folder.
  const fetch = (cpu: "x64" | "arm64") => {
    const asset = file.replace("turnstash", `turnstash-${os}-${cpu}`);
    const get = download({
      url: `https://github.com/Aquitano/aqt/releases/download/turnstash/v${version}/${asset}`,
      sha256: sha256[`${os}-${cpu}`],
      target: `~/.local/share/turnstash/${version}/${file}`,
      executable: true,
    });
    m.step(`turnstash-download-${cpu}`, { check: get, run: get });
  };
  m.match(m.arch, { amd64: () => fetch("x64"), arm64: () => fetch("arm64") });

  const cli = `"$HOME/.local/bin/${file}"`;
  const installed = `cmp -s "$HOME/.local/share/turnstash/${version}/${file}" ${cli}`;
  m.step("turnstash-install", {
    check: shell`${installed}`,
    // Windows renames a program that runs, but does not replace or delete it.
    run: shell`set -eu
mkdir -p "$HOME/.local/bin"
cd "$HOME/.local/share/turnstash"
if [ -e ${cli} ] || [ -L ${cli} ]; then
  ours=
  for own in */${file}; do ! cmp -s "$own" ${cli} || ours=1; done
  [ "$ours" ] || { echo 'This module did not install ~/.local/bin/${file}. Move that file away, then run aqt-rig apply.' >&2; exit 1; }
  mv ${cli} old-$$.exe
fi
ln ${version}/${file} ${cli}
rm -f old-*.exe || :
for own in */${file}; do [ "$own" = ${version}/${file} ] || rm -rf "\${own%/*}" || :; done`,
    // Something else may be at either path by now.
    undo: shell`cd "$HOME/.local/share/turnstash" || exit 0
for own in */${file}; do
  ! cmp -s "$own" ${cli} || rm -f ${cli}
  rm -rf "\${own%/*}"
done
rm -f old-*.exe
rmdir ../turnstash 2>/dev/null || :`,
  });
  m.step("turnstash-sync", {
    check: shell`${installed} && ${cli} schedule status --every 15m`,
    run: shell`${installed} || { echo 'turnstash-install has to succeed first.' >&2; exit 1; }
${cli} schedule install --every 15m`,
    undo: shell`cd "$HOME/.local/share/turnstash" && set -- */${file} && "./$1" schedule uninstall`,
  });
}
