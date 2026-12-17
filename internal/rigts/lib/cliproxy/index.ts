import { download, shell, type Linux, type Secret, type Var } from "aqt-rig";
import { release } from "./release.ts";

type Key = Secret<string> | Var<string>;

export interface CliproxyOptions {
  /** The key the agents of every machine send: the key of their gateway. */
  readonly key: Key;
  /** Turns on the management API, which answers only requests from this machine, a TLS proxy on it included. */
  readonly managementKey?: Key;
}

/**
 * Runs CLIProxyAPI at http://127.0.0.1:8317 as a systemd service of the user, with the logins in ~/.cli-proxy-api. Signing
 * in is yours to do, with the program's own --claude-login and --codex-device-login.
 */
export function cliproxy(m: Linux, { key, managementKey }: CliproxyOptions): void {
  // Written whole, since a key m.json no longer sets stays in the file.
  m.text("~/.config/cliproxyapi/rig.yaml", `config-version: 8
server: { host: 127.0.0.1, port: 8317 }
access: { api-keys: ['${key}'] }
oauth: { auth-dir: ~/.cli-proxy-api }
# Moving a session to another account loses its prompt cache.
routing: { strategy: round-robin, session-affinity: true }
# The control panel is a web page the proxy downloads unpinned.
management: { disable-control-panel: true, secret-key: '${managementKey ?? ""}' }
`);
  // The proxy writes an id and the hash of the management key into its config, so it gets a copy of ours.
  m.text("~/.config/systemd/user/cliproxyapi.service", `[Unit]
Description=CLIProxyAPI, written by aqt-rig

[Service]
WorkingDirectory=%h/.local/share/cliproxyapi
ExecStartPre=/usr/bin/env install -m 600 %h/.config/cliproxyapi/rig.yaml config.yaml
ExecStart=%h/.local/share/cliproxyapi/cli-proxy-api --config %h/.local/share/cliproxyapi/config.yaml
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
`);
  m.match(m.arch, { amd64: () => fetch(m, "amd64"), arm64: () => fetch(m, "arm64") });
  service(m);
}

function fetch(m: Linux, arch: "amd64" | "arm64") {
  // download() never replaces a file, so each release has its own.
  const get = download({ ...release[arch], target: `~/.local/share/cliproxyapi/${release.version}.tar.gz` });
  m.step(`cliproxy-download-${arch}`, { check: get, run: get });
}

function service(m: Linux) {
  // started holds what the running service was started with: its archive, its config and its unit.
  const setup = `
set -euo pipefail
cd "$HOME/.local/share/cliproxyapi"
config="$HOME/.config/cliproxyapi/rig.yaml"
# The config waits for its key.
[ -f "$config" ] || exit 0
wanted=$(cat "$CLIPROXY_VERSION.tar.gz" "$config" "$HOME/.config/systemd/user/cliproxyapi.service" | sha256sum)`;
  m.step("cliproxy-service", {
    env: { CLIPROXY_VERSION: release.version },
    check: shell`${setup}
[ "$(cat started)" = "$wanted" ]
systemctl --user is-active --quiet cliproxyapi.service`,
    run: shell`${setup}
tar -xzf "$CLIPROXY_VERSION.tar.gz" cli-proxy-api
mkdir -p -m 700 "$HOME/.cli-proxy-api"
systemctl --user daemon-reload
systemctl --user restart cliproxyapi.service
sleep 2
if ! systemctl --user is-active --quiet cliproxyapi.service; then
  echo 'the proxy did not stay up; see journalctl --user -u cliproxyapi' >&2
  systemctl --user stop cliproxyapi.service
  exit 1
fi
systemctl --user enable cliproxyapi.service
echo "$wanted" > started`,
    // systemctl exits 5 for a unit it does not have, as when the unit's file is gone already.
    undo: shell`
set -eu
systemctl --user stop cliproxyapi.service || [ $? -eq 5 ]
rm -f "$HOME/.config/systemd/user/default.target.wants/cliproxyapi.service"
rm -f "$HOME/.local/share/cliproxyapi/"{cli-proxy-api,config.yaml,started}
systemctl --user daemon-reload`,
    strictUndo: true,
  });
}
