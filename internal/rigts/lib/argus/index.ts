import { download, pwsh, shell, type HomePath, type Machine, type OS, type Val } from "aqt-rig";
import { release as bundled } from "./release.ts";

type Arch = "amd64" | "arm64";
type Asset = { readonly url: `https://${string}`; readonly sha256: string };
export type WorkerRelease = Readonly<Record<`${OS}_${Arch}`, Asset>>;

type Project = {
  repo: string;
  fetch?: boolean;
  jobs: Record<string, { command: readonly [string, ...string[]]; timeout?: number }>;
};

export type ArgusOptions = {
  url: `https://${string}` | `http://${"localhost" | "127.0.0.1" | "[::1]"}:${number}`;
  /** Override the bundled worker pins or use an argus-worker already on PATH. */
  release?: WorkerRelease | "path";
  /** Require the Rust worker's aqt-rig activation record before it may run jobs. */
  managed?: boolean;
  /** Defaults to the token that aqt-rig init stores for machine reports. */
  tokenFile?: string;
  slots?: number;
  reserveGiB?: number;
  onBattery?: boolean;
  volume?: string;
  configRepo?: string;
  turnstashId?: Val<string>;
  agents?: Record<string, { instructions: string; skills: string }>;
  /** Only the named commands here can be offered. Leave empty for monitoring alone. */
  projects?: Record<string, Project>;
};

/** Configure a machine and run Argus as a service of the current user. */
export function argus(m: Machine, options: ArgusOptions) {
  const {
    release = bundled,
    tokenFile = "../aqt-rig/report.token",
    managed = false,
    ...config
  } = options;
  m.json("~/.config/argus/worker.json", { tokenFile, ...config });
  if (release === "path") {
    service(m, "", "", managed);
    return;
  }
  const amd64 = release[`${m.os}_amd64`];
  const arm64 = release[`${m.os}_arm64`];
  if (!amd64 || !arm64) throw new Error(`argus(): missing worker pins for ${m.os}`);
  m.match(m.arch, {
    amd64: () => binary(m, "amd64", amd64),
    arm64: () => binary(m, "arm64", arm64),
  });
  service(m, amd64.sha256.toLowerCase(), arm64.sha256.toLowerCase(), managed);
}

const folder = ".local/share/argus/workers";
const installed = ".local/share/argus/argus-worker";

function binary(m: Machine, arch: Arch, asset: Asset) {
  const file = m.os === "windows" ? "argus-worker.exe" : "argus-worker";
  const target: HomePath = `~/${folder}/${asset.sha256.toLowerCase()}/${file}`;
  const get = download({ ...asset, target, executable: true });
  m.step(`argus-download-${arch}`, { check: get, run: get });
}

type Action = "status" | "install";

function service(m: Machine, amd64 = "", arm64 = "", managed = false) {
  const env = { ARGUS_ARCH: m.arch, ARGUS_AMD64: amd64, ARGUS_ARM64: arm64 };
  const managedFlag = managed ? "--managed" : "";
  // Rig continues after a failed step. Check the pin before executing a file left at that path.
  // The undo runs the installed copy, which stays in place when the pinned download changes or disappears.
  if (m.os === "windows") {
    const run = (action: Action) => pwsh`
$ErrorActionPreference = 'Stop'
$worker = 'argus-worker'
$sha = if ($env:ARGUS_ARCH -eq 'arm64') { $env:ARGUS_ARM64 } else { $env:ARGUS_AMD64 }
if ($sha) {
  $worker = Join-Path $env:HOME "${folder}/$sha/argus-worker.exe"
  if ((Get-FileHash -LiteralPath $worker -Algorithm SHA256).Hash -ne $sha) { throw 'Argus worker checksum mismatch' }
}
& $worker ${managedFlag} --config (Join-Path $env:HOME '.config/argus/worker.json') service ${action}
exit $LASTEXITCODE`;
    const undo = pwsh`
$ErrorActionPreference = 'Stop'
& (Join-Path $env:USERPROFILE '${installed}.exe') ${managedFlag} --config (Join-Path $env:HOME '.config/argus/worker.json') service uninstall
exit $LASTEXITCODE`;
    m.step("argus-service", { env, check: run("status"), run: run("install"), undo, strictUndo: true });
  } else {
    const run = (action: Action) => shell`
set -eu
worker=argus-worker
sha="$ARGUS_AMD64"
if [ "$ARGUS_ARCH" = arm64 ]; then sha="$ARGUS_ARM64"; fi
if [ -n "$sha" ]; then
  worker="$HOME/${folder}/$sha/argus-worker"
  hash=$(${m.os === "mac" ? "shasum -a 256" : "sha256sum"} < "$worker")
  [ "\${hash%% *}" = "$sha" ] || { echo 'Argus worker checksum mismatch' >&2; exit 1; }
fi
exec "$worker" ${managedFlag} --config "$HOME/.config/argus/worker.json" service ${action}`;
    const undo = shell`exec "$HOME/${installed}" ${managedFlag} --config "$HOME/.config/argus/worker.json" service uninstall`;
    m.step("argus-service", { env, check: run("status"), run: run("install"), undo, strictUndo: true });
  }
}
