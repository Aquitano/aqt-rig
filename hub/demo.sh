#!/usr/bin/env bash
# Runs the brief's nine steps against a local hub, a bare upstream and two throwaway homes.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
root="$(dirname "$here")"
work="${HUB_DEMO_DIR:-/tmp/aqt-rig-hub-demo}"
port="${HUB_PORT:-8787}"
hub="http://127.0.0.1:$port"

# mise must never download, and the stubbed systemctl below keeps status away from the real systemd.
export MISE_OFFLINE=1 AQT_RIG_TIMER_NAME=aqt-rig-hubdemo

rm -rf "$work"
mkdir -p "$work"
cd "$work"

step() { printf '\n=== %s\n' "$*"; }
fleet() { curl -fsS "$hub/api/fleet" | jq -c '.[] | {id, profile, profile_source, assigned, quiet, event, sync, reason: (.reason | if . then "\(.code): \(.message)" else null end), apply, apply_error, in_the_way, extensions_failed, report_error, files_error, reports: .reports.n}'; }
commit() { jq -n --arg message "$1" '{message: $message, files: $ARGS.named}' "${@:2}" | curl -fsS "$hub/api/repo/commit" -H 'Content-Type: application/json' -d @- | jq -c .; }
sync_on() { local m="$1"; shift; { "$work/$m/.local/bin/aqt-rig" --home "$work/$m" sync "$@" 2>&1 && echo "exit 0" || echo "exit $?"; } | sed "s/^/  [$m] /"; }
id_of() { sed -n 's/^id: //p' "$work/$1/.config/aqt-rig/machine.yaml"; }

step "build aqt-rig from this checkout"
(cd "$root" && mise exec -- go build -o "$work/aqt-rig" ./cmd/aqt-rig)
"$work/aqt-rig" --version
git init --quiet --bare -b main "$work/upstream.git"

step "1. start the hub and create the config repo through it"
HUB_DATA="$work/hub" HUB_UPSTREAM="$work/upstream.git" HUB_BINARY="$work/aqt-rig" HUB_PORT="$port" bun "$here/server.ts" >"$work/hub.log" 2>&1 &
hub_pid=$!
[ -n "${HUB_DEMO_KEEP:-}" ] || trap 'kill $hub_pid 2>/dev/null' EXIT
curl -fs --retry 30 --retry-connrefused --retry-delay 0 --retry-max-time 10 -o /dev/null "$hub/api/fleet"
curl -fsS -X POST "$hub/api/repo/create" | jq -c .
commit "feat: profiles lin, devbox and workstation" \
  --rawfile rig.ts "$here/seed/rig.ts" \
  --rawfile devbox/rig.ts "$here/seed/devbox/rig.ts" --rawfile devbox/devboxrc "$here/seed/devbox/devboxrc" \
  --rawfile workstation/rig.ts "$here/seed/workstation/rig.ts" --rawfile workstation/workstationrc "$here/seed/workstation/workstationrc"
git --git-dir="$work/upstream.git" log --oneline main

step "2. enroll machine 1 (lin) and machine 2 (devbox) with the generated command"
for pair in m1:lin m2:devbox; do
  m="${pair%%:*}" profile="${pair#*:}"
  mkdir -p "$work/$m/.local/bin"
  printf '#!/bin/sh\nexit 4\n' >"$work/$m/.local/bin/systemctl"
  chmod 755 "$work/$m/.local/bin/systemctl"
  command="$(curl -fsS "$hub/api/tokens" -H 'Content-Type: application/json' -d "{\"profile\":\"$profile\"}" | jq -r .command)"
  echo "  [$m] $command"
  eval "command_$m=\$command"
  AQT_RIG_HOME="$work/$m" sh -c "$command" 2>&1 | sed "s/^/  [$m] /"
done
echo "  [m1] running machine 1's command a second time:"
AQT_RIG_HOME="$work/m1" sh -c "$command_m1" 2>&1 | sed 's/^/  [m1] /' || true
cat "$work/m1/.config/aqt-rig/machine.yaml" | sed 's/^/  [m1 machine.yaml] /'
stat -c '  [m1 report.token] mode %a' "$work/m1/.config/aqt-rig/report.token"
echo "  fleet after enrollment, before any sync:"
fleet

step "3. sync both"
sync_on m1
sync_on m2
fleet

step "4. assign machine 2 to workstation in the hub, then sync machine 2"
m2="$(id_of m2)"
echo "  (step 5 setup: a real file at ~/.workstationrc on machine 2 before its sync)"
echo 'mine, not the repo' >"$work/m2/.workstationrc"
curl -fsS -o /dev/null -w '  hub answered %{http_code}\n' -d profile=workstation "$hub/machines/$m2/profile"
git --git-dir="$work/upstream.git" log --oneline -1 main
git --git-dir="$work/upstream.git" show main:machines.yaml | sed 's/^/  [machines.yaml] /'
sync_on m2
fleet

step "5. the real file at ~/.workstationrc is in the way and kept"
ls -la "$work/m2/.workstationrc" "$work/m2/.devboxrc" 2>&1 | sed 's/^/  /' || true
echo "  content: $(cat "$work/m2/.workstationrc")"
curl -fsS "$hub/api/fleet" | jq -c --arg id "$m2" '.[] | select(.id == $id) | {in_the_way}'

step "6. block machine 1 with a checkout on another branch"
git -C "$work/m1/.dotfiles" switch --quiet -c elsewhere
sync_on m1
fleet
git -C "$work/m1/.dotfiles" switch --quiet main

step "7. break machine 1's config, sync"
echo "  7a: rig.yaml that does not parse, uncommitted"
cp "$work/m1/.dotfiles/rig.yaml" "$work/rig.yaml.bak"
printf 'sync: [\n' >>"$work/m1/.dotfiles/rig.yaml"
sync_on m1
fleet
cp "$work/rig.yaml.bak" "$work/m1/.dotfiles/rig.yaml"
echo "  7b: machine 1 assigned a profile the repo does not declare (machines.yaml edited by hand, pushed)"
commit "chore(fleet): assign $(id_of m1) to nosuch" --arg machines.yaml "$(git --git-dir="$work/upstream.git" show main:machines.yaml)
$(id_of m1): nosuch"
sync_on m1
fleet
echo "  7c: undo the assignment"
commit "chore(fleet): drop nosuch" --arg machines.yaml "$(git --git-dir="$work/upstream.git" show main:machines.yaml | grep -v nosuch)"
sync_on m1

step "8. the changelog extension, committed through the hub"
commit "feat(extensions): changelog" --rawfile extensions/changelog/index.ts "$here/seed/extensions/changelog/index.ts"
sync_on m1
sync_on m2
for m in m1 m2; do echo "  [$m ~/aqt-rig-changelog.log]"; sed 's/^/    /' "$work/$m/aqt-rig-changelog.log" 2>/dev/null || echo "    (missing)"; done
fleet

step "8b. a failing extension: when does the hub see it?"
commit "feat(extensions): broken" --arg extensions/broken/index.ts 'throw new Error("broken on purpose");'
sync_on m1
curl -fsS "$hub/api/fleet" | jq -c --arg id "$(id_of m1)" '.[] | select(.id == $id) | {after: "first sync", extensions_failed}'
sync_on m1
curl -fsS "$hub/api/fleet" | jq -c --arg id "$(id_of m1)" '.[] | select(.id == $id) | {after: "second sync", extensions_failed}'

step "9. machine 2 goes quiet: advance the hub clock past three intervals, machine 1 syncs again"
curl -fsS "$hub/api/dev/advance" -H 'Content-Type: application/json' -d '{"seconds": 10860}' | jq -c .
sync_on m1
fleet

printf '\nhub log:\n'; sed 's/^/  /' "$work/hub.log"
if [ -n "${HUB_DEMO_KEEP:-}" ]; then echo "hub still running on $hub (pid $hub_pid)"; fi
