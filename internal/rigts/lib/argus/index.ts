import { download, jsonText, pwsh, shell, type HomePath, type Machine, type OS, type Val } from "aqt-rig";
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
} & (
  | { release?: WorkerRelease | "path"; managed?: false }
  /** Managed activation requires an explicitly selected Rust worker during the transition. */
  | { release: WorkerRelease | "path"; managed: true }
);

/** Configure a machine and run Argus as a service of the current user. */
export function argus(m: Machine, options: ArgusOptions) {
  const { release = bundled, managed = false, tokenFile = "../aqt-rig/report.token", ...config } = options;
  if (typeof managed !== "boolean" || (managed && !options.release)) {
    throw new Error("argus(): managed activation needs an explicit Rust worker release or 'path'");
  }
  const policy = jsonText({ tokenFile, ...config });
  m.text(`~/${policyPath}`, policy);
  if (release === "path") {
    service(m, policy, managed);
    return;
  }
  const amd64 = release[`${m.os}_amd64`];
  const arm64 = release[`${m.os}_arm64`];
  if (!amd64 || !arm64) throw new Error(`argus(): missing worker pins for ${m.os}`);
  m.match(m.arch, {
    amd64: () => binary(m, "amd64", amd64),
    arm64: () => binary(m, "arm64", arm64),
  });
  service(m, policy, managed, amd64.sha256.toLowerCase(), arm64.sha256.toLowerCase());
}

const policyPath = ".config/argus/rig-worker.json";
const folder = ".local/share/argus/workers";
const installed = ".local/share/argus/argus-worker";

function binary(m: Machine, arch: Arch, asset: Asset) {
  const file = m.os === "windows" ? "argus-worker.exe" : "argus-worker";
  const target: HomePath = `~/${folder}/${asset.sha256.toLowerCase()}/${file}`;
  const get = download({ ...asset, target, executable: true });
  m.step(`argus-download-${arch}`, { check: get, run: get });
}

type Action = "status" | "install";

function service(m: Machine, policy: Val<string>, managed: boolean, amd64 = "", arm64 = "") {
  const env = {
    ARGUS_ARCH: m.arch, ARGUS_AMD64: amd64, ARGUS_ARM64: arm64, ARGUS_POLICY: policy,
    ...(managed && { ARGUS_MANAGED: "1" }),
  };
  const mode = managed ? " --managed" : "";
  // Rig continues after a failed step. Check the pin before executing a file left at that path.
  // The undo runs the installed copy, which stays in place when the pinned download changes or disappears.
  if (m.os === "windows") {
    const run = (action: Action) => pwsh`
$ErrorActionPreference = 'Stop'
$config = Join-Path $env:HOME '${policyPath}'
if (![string]::Equals([IO.File]::ReadAllText($config), $env:ARGUS_POLICY, [StringComparison]::Ordinal)) { throw 'Argus policy differs from the profile' }
${managed ? "" : "if (Test-Path -LiteralPath \"$config.activation\") { throw 'Argus worker requires managed activation' }"}
$worker = 'argus-worker'
$sha = if ($env:ARGUS_ARCH -eq 'arm64') { $env:ARGUS_ARM64 } else { $env:ARGUS_AMD64 }
if ($sha) {
  $worker = Join-Path $env:HOME "${folder}/$sha/argus-worker.exe"
  if ((Get-FileHash -LiteralPath $worker -Algorithm SHA256).Hash -ne $sha) { throw 'Argus worker checksum mismatch' }
}
& $worker --config $config${mode} service ${action}
exit $LASTEXITCODE`;
    const undo = pwsh`
$ErrorActionPreference = 'Stop'
& (Join-Path $env:USERPROFILE '${installed}.exe') --config (Join-Path $env:HOME '${policyPath}')${mode} service uninstall
exit $LASTEXITCODE`;
    m.step("argus-service", { env, check: run("status"), run: run("install"), undo, strictUndo: true });
  } else {
    const run = (action: Action) => shell`
set -eu
config="$HOME/${policyPath}"
printf '%s' "$ARGUS_POLICY" | cmp -s - "$config" || { echo 'Argus policy differs from the profile' >&2; exit 1; }
${managed ? "" : 'if [ -e "$config.activation" ] || [ -L "$config.activation" ]; then echo "Argus worker requires managed activation" >&2; exit 1; fi'}
worker=argus-worker
sha="$ARGUS_AMD64"
if [ "$ARGUS_ARCH" = arm64 ]; then sha="$ARGUS_ARM64"; fi
if [ -n "$sha" ]; then
  worker="$HOME/${folder}/$sha/argus-worker"
  hash=$(${m.os === "mac" ? "shasum -a 256" : "sha256sum"} < "$worker")
  [ "\${hash%% *}" = "$sha" ] || { echo 'Argus worker checksum mismatch' >&2; exit 1; }
fi
exec "$worker" --config "$config"${mode} service ${action}`;
    const undo = shell`exec "$HOME/${installed}" --config "$HOME/${policyPath}"${mode} service uninstall`;
    m.step("argus-service", { env, check: run("status"), run: run("install"), undo, strictUndo: true });
  }
}
