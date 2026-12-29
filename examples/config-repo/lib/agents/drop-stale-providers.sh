#!/bin/sh
# Drop the OpenCode 2 gateway keys that OpenCode 1 rejects. Other keys stay.
# check: exit 1 when those keys are still there, so the step runs. Otherwise exit 0.
set -eu
mode=${1:-drop}
file="${HOME}/.config/opencode/opencode.json"

run_python() {
  "$1" - "$mode" "$file" <<'PY'
import json
import sys
from pathlib import Path

mode, path = sys.argv[1], Path(sys.argv[2])
names = ("anthropic", "openai")

def old_gateway(entry):
    return isinstance(entry, dict) and set(entry) <= {"settings"} and "settings" in entry

def stale(data):
    providers = data.get("providers") if isinstance(data, dict) else None
    return isinstance(providers, dict) and any(old_gateway(providers.get(name)) for name in names)

if not path.is_file():
    sys.exit(0)
try:
    data = json.loads(path.read_text())
except (OSError, json.JSONDecodeError):
    sys.exit(0 if mode == "check" else 1)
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
path.write_text(json.dumps(data, indent=2) + "\n")
PY
}

run_node() {
  node - "$mode" "$file" <<'JS'
const fs = require("fs");
const [mode, path] = process.argv.slice(1);
const names = ["anthropic", "openai"];
const oldGateway = (entry) =>
  entry && typeof entry === "object" && !Array.isArray(entry) &&
  Object.keys(entry).length === 1 && Object.prototype.hasOwnProperty.call(entry, "settings");
const stale = (data) =>
  data && typeof data === "object" && data.providers && typeof data.providers === "object" &&
  names.some((name) => oldGateway(data.providers[name]));

if (!fs.existsSync(path)) process.exit(0);
let data;
try {
  data = JSON.parse(fs.readFileSync(path, "utf8"));
} catch {
  process.exit(mode === "check" ? 0 : 1);
}
if (mode === "check") process.exit(stale(data) ? 1 : 0);
if (!stale(data)) process.exit(0);
for (const name of names) {
  if (oldGateway(data.providers[name])) delete data.providers[name];
}
if (Object.keys(data.providers).length === 0) delete data.providers;
fs.writeFileSync(path, JSON.stringify(data, null, 2) + "\n");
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
