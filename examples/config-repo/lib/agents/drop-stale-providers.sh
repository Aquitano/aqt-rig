#!/bin/sh
# Drop the OpenCode 2 gateway keys that Rig wrote and OpenCode 1 rejects. Other keys stay.
# check: exit 1 when those keys are still there, so the step runs. Otherwise exit 0.
set -eu
mode=${1:-drop}
file="${HOME}/.config/opencode/opencode.json"

# A fresh machine has no file yet, so the check needs no interpreter. An owner-created
# link stays until apply replaces it; this step does not take that decision.
if [ -L "$file" ] || [ ! -f "$file" ]; then
  exit 0
fi

run_python() {
  "$1" - "$mode" "$file" <<'PY'
import json
import os
import sys
import tempfile
from pathlib import Path

mode, path = sys.argv[1], Path(sys.argv[2])
names = ("anthropic", "openai")

def old_gateway(entry):
    # The old module wrote only settings.baseURL, and apiKey when a gateway key was set.
    if not isinstance(entry, dict) or set(entry) != {"settings"}:
        return False
    settings = entry["settings"]
    if not isinstance(settings, dict):
        return False
    keys = set(settings)
    return "baseURL" in keys and keys <= {"baseURL", "apiKey"}

def stale(data):
    providers = data.get("providers") if isinstance(data, dict) else None
    return isinstance(providers, dict) and any(old_gateway(providers.get(name)) for name in names)

def publish(path, text):
    mode = path.stat().st_mode
    fd, tmp = tempfile.mkstemp(prefix=f".{path.name}.", dir=path.parent)
    try:
        with os.fdopen(fd, "w") as out:
            out.write(text)
            out.flush()
            os.fsync(out.fileno())
        os.chmod(tmp, mode)
        os.replace(tmp, path)
    except Exception:
        try:
            os.unlink(tmp)
        except OSError:
            pass
        raise

try:
    raw = path.read_bytes()
    bom = raw.startswith(b"\xef\xbb\xbf")
    data = json.loads(raw[3:] if bom else raw)
except (OSError, UnicodeDecodeError, json.JSONDecodeError):
    sys.exit(1)
if mode == "check":
    sys.exit(1 if stale(data) else 0)
if not stale(data):
    sys.exit(0)
providers = data["providers"]
for name in names:
    if old_gateway(providers.get(name)):
        del providers[name]
if not providers:
    del data["providers"]
text = json.dumps(data, indent=2) + "\n"
publish(path, ("\ufeff" + text) if bom else text)
PY
}

run_node() {
  node - "$mode" "$file" <<'JS'
const fs = require("fs");
const path = require("path");
const [mode, file] = process.argv.slice(2);
const names = ["anthropic", "openai"];
const oldGateway = (entry) => {
  if (!entry || typeof entry !== "object" || Array.isArray(entry)) return false;
  if (Object.keys(entry).length !== 1 || !Object.prototype.hasOwnProperty.call(entry, "settings")) return false;
  const settings = entry.settings;
  if (!settings || typeof settings !== "object" || Array.isArray(settings)) return false;
  const keys = Object.keys(settings);
  return keys.includes("baseURL") && keys.every((key) => key === "baseURL" || key === "apiKey");
};
const stale = (data) =>
  data && typeof data === "object" && data.providers && typeof data.providers === "object" &&
  names.some((name) => oldGateway(data.providers[name]));

let data;
let bom = false;
try {
  const raw = fs.readFileSync(file);
  bom = raw.length >= 3 && raw[0] === 0xef && raw[1] === 0xbb && raw[2] === 0xbf;
  data = JSON.parse((bom ? raw.subarray(3) : raw).toString("utf8"));
} catch {
  process.exit(1);
}
if (mode === "check") process.exit(stale(data) ? 1 : 0);
if (!stale(data)) process.exit(0);
for (const name of names) {
  if (oldGateway(data.providers[name])) delete data.providers[name];
}
if (Object.keys(data.providers).length === 0) delete data.providers;
const text = (bom ? "\ufeff" : "") + JSON.stringify(data, null, 2) + "\n";
const modeBits = fs.statSync(file).mode;
const tmp = path.join(path.dirname(file), `.${path.basename(file)}.${process.pid}`);
try {
  const fd = fs.openSync(tmp, "w", modeBits);
  const bytes = Buffer.from(text);
  let written = 0;
  while (written < bytes.length) {
    const n = fs.writeSync(fd, bytes, written, bytes.length - written);
    if (n <= 0) throw new Error("short write");
    written += n;
  }
  fs.fsyncSync(fd);
  fs.closeSync(fd);
  fs.chmodSync(tmp, modeBits);
  fs.renameSync(tmp, file);
} catch (error) {
  try { fs.unlinkSync(tmp); } catch {}
  throw error;
}
JS
}

if command -v python3 >/dev/null 2>&1; then
  run_python python3
elif command -v python >/dev/null 2>&1; then
  run_python python
elif command -v node >/dev/null 2>&1; then
  run_node
else
  echo "drop-stale-providers.sh needs python3 or node to edit opencode.json" >&2
  exit 1
fi
