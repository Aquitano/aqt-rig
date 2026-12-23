#!/bin/sh
# What the stories cannot show on macOS and Linux: a job of the real launchd or systemd that syncs, and
# one that installs the release the repo pins and hands over to it. It writes into the home folder of
# the user, so it runs only on a machine of GitHub that is thrown away.
#
# real.sh <aqt-rig release 0.9.0> <aqt-rig release 0.10.0>
set -u
[ "${GITHUB_ACTIONS:-}" = true ] && [ "${RUNNER_ENVIRONMENT:-}" = github-hosted ] ||
  { echo "real.sh changes the home folder and the scheduler of this user, so it runs only on a GitHub-hosted runner" >&2; exit 2; }
[ $# = 2 ] && [ -f "$1" ] && [ -f "$2" ] || { echo "usage: real.sh <release 0.9.0> <release 0.10.0>" >&2; exit 2; }
old=$(realpath "$1") new=$(realpath "$2") failed=0
root=$(mktemp -d) && root=$(realpath "$root") || exit 2
export AQT_RIG_TIMER_NAME="aqt-rig-check-$$"
job="$AQT_RIG_TIMER_NAME-sync"
if [ "$(uname)" = Darwin ]; then os=mac; else os=linux; export XDG_RUNTIME_DIR="/run/user/$(id -u)"; fi
log="$HOME/.local/state/aqt-rig/sync.log"

check() {
  if [ "$2" = 0 ]; then echo "ok    $1"; return; fi
  echo "WRONG $1"; failed=1; shift 2
  [ $# = 0 ] || printf '%s\n' "$@"
}
loaded() { if [ $os = mac ]; then launchctl print "gui/$(id -u)/$job" 2>&1; else systemctl --user is-active "$job.timer" 2>&1; fi; }
start() { if [ $os = mac ]; then launchctl kickstart "gui/$(id -u)/$job"; else systemctl --user start "$job.service"; fi; }
# A run that is already at work swallows the start, so the job is asked again until its result is there.
syncs() { n=0; while [ $n -lt 8 ]; do start; for _ in 1 2 3 4 5; do grep -qs "$1" "$HOME/.aqt-rig-real" && return 0; sleep 1; done; n=$((n + 1)); done; return 1; }
config() {
  cat > "$2/rig.ts" <<RIG
import { profile, rig } from "aqt-rig"
export default rig({ profiles: { main: profile("$os", (m) => { m.text("~/.aqt-rig-real", "$1\n") }) }, default: { $os: "main" } })
RIG
}
trap '"$old" timer off --repo "$root/repo" > /dev/null 2>&1; rm -rf "$root"' EXIT

mkdir -p "$root/rigs/0.9.0" "$HOME/.local/bin" "$HOME/.config/aqt-rig"
rig="$root/rigs/0.9.0/aqt-rig"; cp "$old" "$rig"
export GIT_AUTHOR_NAME=me GIT_AUTHOR_EMAIL=me@example.test GIT_COMMITTER_NAME=me GIT_COMMITTER_EMAIL=me@example.test
git init -q --bare -b main "$root/remote.git"; git init -q -b main "$root/repo"
: > "$root/repo/rig.yaml"; config first "$root/repo"
git -C "$root/repo" add -A; git -C "$root/repo" commit -qm first
git -C "$root/repo" remote add origin "$root/remote.git"; git -C "$root/repo" push -qu origin main
git clone -q "$root/remote.git" "$root/other"

# A stand-in for mise, in the first folder the job looks for tools.
cat > "$HOME/.local/bin/mise" <<MISE
#!/bin/sh
one='{"version":"0.9.0","install_path":"$root/rigs/0.9.0","installed":true,"active":true}'
two='{"version":"0.10.0","install_path":"$root/rigs/0.10.0","installed":true,"active":false}'
case "\$1" in
ls) if [ -e "$root/rigs/0.10.0" ]; then echo "[\$one,\$two]"; else echo "[\$one]"; fi ;;
install) mkdir "$root/rigs/0.10.0" && cp "$new" "$root/rigs/0.10.0/aqt-rig" ;;
esac
MISE
chmod +x "$HOME/.local/bin/mise"; echo "self_upgrade: on" > "$HOME/.config/aqt-rig/machine.yaml"

said=$("$rig" timer on --json --repo "$root/repo" 2>&1); echo "$said" | grep -q '"state": *"on"'; check "timer on makes a job" $? "$said"
said=$(loaded); check "the scheduler has it" $? "$said"
syncs first; check "the job syncs" $? "$(loaded)" "$(cat "$log" 2>&1)"
said=$("$rig" timer on --json --repo "$root/repo" 2>&1); again=$?
loaded > /dev/null || again=1; check "timer on takes the place of a job that is there" $again "$said" "$(loaded)"

echo 'rig: "0.10.0"' > "$root/other/rig.yaml"; config second "$root/other"
git -C "$root/other" commit -qam second; git -C "$root/other" push -q
syncs second; check "the job installs the pinned release, which goes on with the sync" $? "$(loaded)" "$(cat "$log" 2>&1)"
said=$(loaded); check "the job is still there" $? "$said"
if [ $os = mac ]; then file="$HOME/Library/LaunchAgents/$job.plist"; else file="$HOME/.config/systemd/user/$job.service"; fi
grep -q "rigs/0.9.0/" "$file"; check "and the run left it as it was" $? "$(cat "$file" 2>&1)"

said=$("$rig" timer off --repo "$root/repo" 2>&1)
# launchd ends a job that is still at work before it lets go of it.
n=0 gone=1; while [ $n -lt 20 ]; do loaded > /dev/null || { gone=0; break; }; n=$((n + 1)); sleep 1; done
check "timer off removes it" $gone "$said" "$(loaded)"
exit $failed
