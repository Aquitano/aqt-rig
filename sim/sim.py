"""Throwaway simulation of the aqt-rig `sync` and `apply` rules in interface-v2.md.

Three machines (pc, mac, devbox) share one bare remote. `sync` follows the spec step by step.
Each scenario states what the spec promises and checks it. Run: python sim.py [scenario...]
"""

from __future__ import annotations

import hashlib
import json
import os
import shutil
import subprocess
import sys
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parent / "work"
SCOPE = "skills"
MANIFEST = "manifest.json"
# The lock file aqt-rig builds from the TypeScript: here a hash of the source files.
LOCK = "rig.lock.yaml"
SOURCE = "rig.ts"
# A module rig.ts imports, hashed into the lock file when it exists.
MODULE = "mods.ts"
# With lock: local in rig.yaml, each machine builds this ignored lock file itself.
LOCAL_LOCK = ".rig/" + LOCK
QUIET = 600
ENV = {**os.environ, "GIT_CONFIG_NOSYSTEM": "1", "GIT_TERMINAL_PROMPT": "0"}
RESULTS: list[tuple[str, str, bool, str]] = []


def git(cwd: Path, *args: str, check: bool = True) -> subprocess.CompletedProcess[str]:
    done = subprocess.run(["git", *args], cwd=cwd, env=ENV, capture_output=True, text=True, stdin=subprocess.DEVNULL, timeout=60)
    if check and done.returncode != 0:
        raise RuntimeError(f"git {' '.join(args)} in {cwd.name}: {done.stderr.strip()}")
    return done


def out(cwd: Path, *args: str) -> str:
    return git(cwd, *args).stdout.strip()


class Machine:
    writes = 0

    def __init__(self, base: Path, name: str):
        self.name, self.repo, self.home = name, base / name / "repo", base / name / "home"
        self.state_file = base / name / "state.json"
        self.home.mkdir(parents=True, exist_ok=True)

    @property
    def state(self) -> dict:
        return json.loads(self.state_file.read_text()) if self.state_file.exists() else {}

    def save(self, **changes) -> None:
        self.state_file.write_text(json.dumps({**self.state, **changes}, indent=1))

    def write(self, path: str, text: str, age: int = QUIET * 2) -> None:
        file = self.repo / path
        file.parent.mkdir(parents=True, exist_ok=True)
        file.write_text(text, encoding="utf-8", newline="\n")
        # Backdated files of equal size within one second look unchanged to git, so every write gets its own second.
        Machine.writes += 2
        stamp = time.time() - age - Machine.writes
        os.utime(file, (stamp, stamp))
        for folder in file.parents:
            if folder == self.repo:
                break
            os.utime(folder, (stamp, stamp))

    def settle(self, path: str = SCOPE) -> None:
        """Pretends the last change under a folder happened long ago."""
        stamp = time.time() - QUIET * 2
        for folder in [self.repo / path, *(p for p in (self.repo / path).rglob("*") if p.is_dir())]:
            os.utime(folder, (stamp, stamp))

    def read(self, path: str) -> str | None:
        file = self.repo / path
        return file.read_text(encoding="utf-8") if file.exists() else None

    def head(self) -> str:
        """Empty before the first commit."""
        return git(self.repo, "rev-parse", "-q", "--verify", "HEAD", check=False).stdout.strip()

    def snapshot(self) -> str:
        digest = hashlib.sha1(out(self.repo, "rev-parse", "HEAD").encode())
        digest.update(out(self.repo, "status", "--porcelain", "-uall").encode())
        for file in sorted(p for p in self.repo.rglob("*") if p.is_file() and ".git" not in p.parts):
            digest.update(str(file.relative_to(self.repo)).encode() + file.read_bytes())
        return digest.hexdigest()

    def markers(self) -> int:
        return sum(1 for p in self.repo.rglob("*") if p.is_file() and ".git" not in p.parts and b"<<<<<<<" in p.read_bytes())


def setup(name: str) -> dict[str, Machine]:
    base = ROOT / name
    if base.exists():
        # Git marks object files read-only, which stops rmtree on Windows.
        shutil.rmtree(base, onexc=lambda _f, path, _e: (os.chmod(path, 0o700), os.unlink(path)))
    base.mkdir(parents=True)
    config = base / "gitconfig"
    # Signing is required but unavailable, as on a timer without a key agent.
    config.write_text("[user]\n name = sim\n email = sim@x\n[init]\n defaultBranch = main\n[core]\n autocrlf = false\n[commit]\n gpgsign = true\n[gpg]\n program = false\n")
    ENV["GIT_CONFIG_GLOBAL"] = str(config)
    git(base, "init", "-q", "--bare", "remote.git")
    machines = {n: Machine(base, n) for n in ("pc", "mac", "devbox")}
    pc = machines["pc"]
    git(base, "clone", "-q", "remote.git", str(pc.repo))
    for skill in ("own-a", "own-b", "copied"):
        pc.write(f"{SCOPE}/{skill}/SKILL.md", f"line1\nline2 {skill} v1\nline3\n")
    pc.write(MANIFEST, json.dumps(["copied"]))
    pc.write("settings.template.json", json.dumps({"model": "opus", "env": {"TIMEOUT": "120000"}, "theme": "dark"}, indent=1))
    pc.write("gitconfig.template", "[user]\n  name = me\n")
    pc.write("zshrc", "alias v1\n")
    git(pc.repo, "add", "-A")
    git(pc.repo, "-c", "commit.gpgsign=false", "commit", "-qm", "base")
    git(pc.repo, "push", "-q", "origin", "main")
    for other in ("mac", "devbox"):
        git(base, "clone", "-q", "remote.git", str(machines[other].repo))
    for machine in machines.values():
        apply(machine)
    return machines


def manual_commit(machine: Machine, message: str) -> None:
    git(machine.repo, "add", "-A")
    git(machine.repo, "-c", "commit.gpgsign=false", "commit", "-qm", message)


# ---- apply -----------------------------------------------------------------

GENERATED = {"settings.json": "settings.template.json", "gitconfig": "gitconfig.template"}
# Everything apply reads to decide what a machine gets.
INPUTS = {*GENERATED.values(), "config.yaml"}
MISSING = object()


def merge_keys(base, disk, new, path=""):
    if isinstance(base, dict) and isinstance(disk, dict) and isinstance(new, dict):
        merged, conflicts = {}, []
        for key in dict.fromkeys([*disk, *new, *base]):
            value, sub = merge_keys(base.get(key, MISSING), disk.get(key, MISSING), new.get(key, MISSING), f"{path}.{key}" if path else key)
            conflicts += sub
            if value is not MISSING:
                merged[key] = value
        return merged, conflicts
    def eq(a, b) -> bool:
        return (a is MISSING) == (b is MISSING) and (a is MISSING or canonical(a) == canonical(b))

    if eq(disk, base):
        return new, []
    if eq(new, base) or eq(new, disk):
        return disk, []
    return disk, [path]


def canonical(value) -> str:
    """Python treats true and 1 as equal; JSON does not."""
    return json.dumps(value, sort_keys=True)


def local_mode(repo: Path) -> bool:
    rig = repo / "rig.yaml"
    return rig.exists() and "lock: local" in rig.read_text()


def build_local(machine: Machine) -> str:
    """An unattended apply with lock: local builds its own lock file; "" when it is fresh after."""
    lock = machine.repo / LOCAL_LOCK
    if lock.exists() and lock.read_text() == built_lock(machine.repo):
        return ""
    if (machine.home / "NO_RUNTIME").exists():
        return f"{LOCAL_LOCK} could not be built here: the runtime is not installed"
    lock.parent.mkdir(parents=True, exist_ok=True)
    lock.write_text(built_lock(machine.repo))
    return ""


def apply(machine: Machine, unattended: bool = False) -> dict:
    report: dict = {"generated": {}, "failed": []}
    bases = dict(machine.state.get("bases", {}))
    drafts = sorted(dirty_paths(machine) & (INPUTS | {"rig.yaml", SOURCE, MODULE})) if unattended else []
    if unattended and local_mode(machine.repo) and not drafts:
        unbuilt = build_local(machine)
        if unbuilt:
            # Held back: nothing of the config applies from a lock file that is not fresh.
            report["held"] = unbuilt
            machine.save(applied_head=machine.head(), apply_failed=False, apply_pending=True)
            return report
    for target, template in GENERATED.items():
        if drafts:
            report["generated"][target] = f"skipped, config has uncommitted changes: {', '.join(drafts)}"
            continue
        rendered = (machine.repo / template).read_text(encoding="utf-8")
        dest = machine.home / target
        disk = dest.read_text(encoding="utf-8") if dest.exists() else None
        base = bases.get(target)
        is_json = target.endswith(".json")
        same = (lambda a, b: canonical(json.loads(a)) == canonical(json.loads(b))) if is_json else (lambda a, b: a == b)
        if is_json and disk is not None:
            try:
                json.loads(disk)
            except json.JSONDecodeError as error:
                # G. A half-written settings file is kept; the problem is recorded and retried.
                report["generated"][target] = f"kept, not valid JSON: {error.msg}"
                report["failed"].append(target)
                continue
        if disk is None or (base is not None and same(disk, base)):
            if disk is None or not same(disk, rendered):
                dest.write_text(rendered, encoding="utf-8", newline="\n")
                report["generated"][target] = "written"
            bases[target] = rendered
        elif same(disk, rendered):
            bases[target] = rendered
        elif base is not None and same(rendered, base):
            report["generated"][target] = "app-edited, kept"
        elif is_json and base is not None:
            merged, conflicts = merge_keys(json.loads(base), json.loads(disk), json.loads(rendered))
            dest.write_text(json.dumps(merged, indent=1), encoding="utf-8", newline="\n")
            bases[target] = rendered
            report["generated"][target] = f"merged, both changed: {conflicts}" if conflicts else "merged"
        else:
            report["generated"][target] = "kept, template update waiting"
    links = sorted(p.name for p in (machine.repo / SCOPE).iterdir() if p.is_dir()) if (machine.repo / SCOPE).is_dir() else []
    if (machine.home / "FAIL_STEP").exists():
        report["failed"].append("step")
    machine.save(bases=bases, links=links, applied_head=machine.head(), apply_failed=bool(report["failed"]), apply_pending=bool(drafts))
    return report


# ---- sync ------------------------------------------------------------------


def built_lock(repo: Path) -> str:
    digest = hashlib.sha1((repo / SOURCE).read_bytes())
    if (repo / MODULE).exists():
        digest.update((repo / MODULE).read_bytes())
    return "built from " + digest.hexdigest()[:12] + "\n"


def lock_fresh(repo: Path) -> bool:
    return (repo / SOURCE).exists() and (repo / LOCK).exists() and (repo / LOCK).read_text() == built_lock(repo)


def lock_only_rebuilt(repo: Path, overlap: list[str]) -> bool:
    """The only thing in the way is a tracked lock file that apply rebuilt and nobody staged."""
    tracked = git(repo, "ls-files", "--error-unmatch", "--", LOCK, check=False).returncode == 0
    staged = out(repo, "diff", "--cached", "--name-only", "--", LOCK)
    return overlap == [LOCK] and tracked and not staged and lock_fresh(repo)


def dirty_paths(machine: Machine) -> set[str]:
    lines = git(machine.repo, "status", "--porcelain", "-uall").stdout.splitlines()
    return {line[3:].split(" -> ")[-1].strip('"') for line in lines}


def sync(machine: Machine) -> dict:
    try:
        return run_sync(machine)
    except RuntimeError as error:
        # A failure nobody planned for must never leave the saved state at ok.
        result = {"state": "error", "committed": [], "waiting": [], "pushed": False, "held": 0, "applied": None, "why": " ".join(str(error).split())[:300]}
        machine.save(sync=result)
        return result


def run_sync(machine: Machine) -> dict:
    repo = machine.repo
    result: dict = {"state": "ok", "committed": [], "waiting": [], "pushed": False, "held": 0, "applied": None, "why": "", "local_only": False}

    def stop(state: str, why: str) -> dict:
        result.update(state=state, why=why)
        machine.save(sync=result)
        return result

    # 0. states in which sync touches nothing
    branch = git(repo, "symbolic-ref", "-q", "--short", "HEAD", check=False).stdout.strip()
    if branch != "main":
        return stop("blocked", f"not on main ({branch or 'detached HEAD'})")
    if git(repo, "rev-parse", "-q", "--verify", "@{u}", check=False).returncode != 0:
        # A repo with no remote at all is local only: there is nothing to fetch or push.
        if out(repo, "remote"):
            return stop("blocked", "main has no upstream")
        result["local_only"] = True
    git_dir = repo / ".git"
    if (git_dir / "MERGE_HEAD").exists() or (git_dir / "rebase-merge").exists() or (git_dir / "rebase-apply").exists():
        return stop("blocked", "a merge or rebase is in progress")

    # 1. commit own skills that have been quiet
    manifest = set(json.loads((repo / MANIFEST).read_text())) if (repo / MANIFEST).exists() else set()
    changed: dict[str, list[str]] = {}
    for path in dirty_paths(machine):
        parts = path.split("/")
        if parts[0] == SCOPE and len(parts) > 1:
            changed.setdefault(parts[1], []).append(path)
        else:
            result["waiting"].append(path)
    now = time.time()
    ready = []
    for skill, paths in sorted(changed.items()):
        folder = repo / SCOPE / skill
        # A deletion leaves no file to date, but it changes the folder that held it.
        entries = [folder, *folder.rglob("*")] if folder.is_dir() else [repo / SCOPE]
        staged = out(repo, "diff", "--cached", "--name-only", "--", f"{SCOPE}/{skill}")
        if skill in manifest:
            result["waiting"] += paths
        elif staged:
            # Committing would overwrite the staged version with the working-tree one.
            result["waiting"] += paths
        elif any(now - entry.stat().st_mtime < QUIET for entry in entries):
            result["waiting"] += paths
        else:
            ready.append(skill)
    # The first commit is the owner's.
    if ready and machine.head():
        specs = [f"{SCOPE}/{skill}" for skill in ready]
        git(repo, "add", "-A", "--", *specs)
        git(repo, "-c", "commit.gpgsign=false", "commit", "-q", "-m", f"sync: skills from {machine.name}", "--", *specs)
        result["committed"] = ready

    # 2. fetch
    if not result["local_only"] and git(repo, "fetch", "-q", check=False).returncode != 0:
        return stop("offline", "fetch failed")

    # 3. fast-forward or merge, never over local work
    ahead = 0 if result["local_only"] else int(out(repo, "rev-list", "--count", "@{u}..HEAD"))
    behind = 0 if result["local_only"] else int(out(repo, "rev-list", "--count", "HEAD..@{u}"))
    if behind:
        incoming = set(out(repo, "diff", "--name-only", "HEAD...@{u}").splitlines())
        overlap = sorted(incoming & dirty_paths(machine))
        if ahead:
            test = git(repo, "merge-tree", "--write-tree", "--name-only", "HEAD", "@{u}", check=False)
            if test.returncode != 0:
                files = [line for line in test.stdout.split("\n\n")[0].splitlines()[1:] if line]
                return stop("conflict", ", ".join(files))
        lock_in_the_way = lock_only_rebuilt(repo, overlap)
        if lock_in_the_way:
            overlap = []
        if overlap:
            return stop("blocked", f"local edit in the way: {', '.join(overlap)}")
        if ahead:
            # Build the merge commit without touching the working tree, then fast-forward to it,
            # so a run cut off half-way never leaves a merge open.
            tree = test.stdout.splitlines()[0]
            merge = out(repo, "-c", "commit.gpgsign=false", "commit-tree", tree, "-p", "HEAD", "-p", "@{u}", "-m", f"sync: merge on {machine.name}")
            moved = git(repo, "merge", "-q", "--ff-only", merge, check=False)
        else:
            moved = git(repo, "merge", "-q", "--ff-only", "@{u}", check=False)
        if moved.returncode != 0 and lock_in_the_way:
            # Only after git refused: put back HEAD's lock file, try once more, and put the rebuilt
            # bytes back when that fails too. The next apply at a terminal builds it again.
            rebuilt = (repo / LOCK).read_bytes()
            head_lock = subprocess.run(["git", "show", f"HEAD:{LOCK}"], cwd=repo, env=ENV, capture_output=True, check=True).stdout
            (repo / LOCK).write_bytes(head_lock)
            target = merge if ahead else "@{u}"
            moved = git(repo, "merge", "-q", "--ff-only", target, check=False)
            if moved.returncode != 0:
                (repo / LOCK).write_bytes(rebuilt)
            else:
                result["restored"] = LOCK
        if moved.returncode != 0:
            return stop("blocked", "git refused the update: " + " ".join(moved.stderr.split())[:300])

    # 4. push only commits that stay inside the scope
    unpushed = 0 if result["local_only"] else int(out(repo, "rev-list", "--count", "@{u}..HEAD"))
    if unpushed:
        # Compare trees: a log of file names lists nothing for a merge commit, so a hand-made merge could carry other files.
        touched = [p for p in out(repo, "diff", "--name-only", "@{u}", "HEAD").splitlines() if p]
        manifest_now = set(json.loads((repo / MANIFEST).read_text())) if (repo / MANIFEST).exists() else set()

        def own_skill(path: str) -> bool:
            parts = path.split("/")
            return parts[0] == SCOPE and len(parts) > 1 and parts[1] not in manifest_now

        if all(own_skill(p) for p in touched):
            pushed = git(repo, "push", "-q", "origin", "main", check=False).returncode == 0
            result["pushed"] = pushed
            if not pushed:
                result.update(state="push-failed", why="push rejected, retried next run")
        else:
            result["held"] = unpushed

    # 5. apply when the checkout moved or a step failed last time
    local_lock_wanted = local_mode(repo) and machine.read(LOCAL_LOCK) != built_lock(repo)
    if machine.state.get("applied_head") != machine.head() or machine.state.get("apply_failed") or machine.state.get("apply_pending") or local_lock_wanted:
        result["applied"] = apply(machine, unattended=True)
    machine.save(sync=result)
    return result


# ---- scenarios -------------------------------------------------------------


def check(scenario: str, promise: str, ok: bool, detail: str = "") -> None:
    RESULTS.append((scenario, promise, bool(ok), detail))


def rounds(machines: dict[str, Machine], count: int = 2) -> None:
    for _ in range(count):
        for machine in machines.values():
            sync(machine)


def same_head(machines: dict[str, Machine]) -> bool:
    return len({m.head() for m in machines.values()}) == 1


def s01_edit_travels():
    m = setup("s01")
    m["pc"].write("skills/own-a/SKILL.md", "line1\nline2 own-a PC\nline3\n")
    rounds(m)
    check("01 edit travels", "an own-skill edit on the pc reaches mac and devbox", m["devbox"].read("skills/own-a/SKILL.md") == m["pc"].read("skills/own-a/SKILL.md") and same_head(m))
    before = [x.head() for x in m.values()]
    rounds(m)
    check("01 edit travels", "further runs create no commits", before == [x.head() for x in m.values()])


def s02_quiet_period():
    m = setup("s02")
    m["pc"].write("skills/own-a/SKILL.md", "half written\n", age=5)
    first = sync(m["pc"])
    check("02 quiet period", "a skill edited seconds ago is not committed", first["committed"] == [] and "skills/own-a/SKILL.md" in first["waiting"])
    m["pc"].write("skills/own-a/SKILL.md", "finished\n")
    m["pc"].write("skills/own-a/notes.md", "still typing\n", age=5)
    second = sync(m["pc"])
    check("02 quiet period", "one fresh file holds the whole skill back", second["committed"] == [])
    m["pc"].write("skills/own-a/notes.md", "done\n")
    third = sync(m["pc"])
    check("02 quiet period", "once quiet, the skill is committed and pushed", third["committed"] == ["own-a"] and third["pushed"])


def s03_copied_skills():
    m = setup("s03")
    m["pc"].write("skills/copied/SKILL.md", "half-done upstream update\n")
    m["pc"].write("skills/copied/feedback.md", "agent note\n")
    result = sync(m["pc"])
    check("03 copied skills", "a skill listed in the manifest is never committed by sync", result["committed"] == [] and not result["pushed"] and len(result["waiting"]) == 2)
    m["mac"].write("skills/copied/SKILL.md", "proper update from upstream\n")
    manual_commit(m["mac"], "feat(skills): bump copied")
    git(m["mac"].repo, "push", "-q", "origin", "main")
    before = m["pc"].snapshot()
    result = sync(m["pc"])
    check("03 copied skills", "an incoming update to a file with a local edit blocks, tree untouched", result["state"] == "blocked" and m["pc"].snapshot() == before, result["why"])


def s04_conflict_and_resolution():
    m = setup("s04")
    m["pc"].write("skills/own-a/SKILL.md", "line1\nline2 own-a PC\nline3\n")
    m["mac"].write("skills/own-a/SKILL.md", "line1\nline2 own-a MAC\nline3\n")
    sync(m["pc"])
    committed_head = None
    result = sync(m["mac"])
    committed_head = m["mac"].head()
    check("04 conflict", "the second machine reports a conflict and names the file", result["state"] == "conflict" and "skills/own-a/SKILL.md" in result["why"], result["why"])
    check("04 conflict", "no conflict markers, no merge left in progress", m["mac"].markers() == 0 and not (m["mac"].repo / ".git" / "MERGE_HEAD").exists())
    check("04 conflict", "its own version is safe in a local commit", "MAC" in out(m["mac"].repo, "show", "HEAD:skills/own-a/SKILL.md"))
    m["pc"].write("skills/own-b/SKILL.md", "own-b PC\n")
    m["mac"].write("skills/own-b/extra.md", "mac extra\n")
    rounds(m, 1)
    check("04 conflict", "while it lasts, the machine neither receives nor pushes (frozen, as the owner accepted)", m["mac"].read("skills/own-b/SKILL.md") != "own-b PC\n" and m["devbox"].read("skills/own-b/extra.md") is None)
    # an agent resolves it with plain git
    git(m["mac"].repo, "-c", "commit.gpgsign=false", "merge", "--no-edit", "@{u}", check=False)
    mid = sync(m["mac"])
    check("04 conflict", "a sync during the open merge touches nothing", mid["state"] == "blocked" and mid["committed"] == [], mid["why"])
    m["mac"].write("skills/own-a/SKILL.md", "line1\nline2 own-a PC and MAC\nline3\n")
    git(m["mac"].repo, "add", "-A")
    git(m["mac"].repo, "-c", "commit.gpgsign=false", "commit", "-qm", "merge: resolve own-a")
    rounds(m)
    check("04 conflict", "after the resolution all three converge", same_head(m) and "PC and MAC" in (m["devbox"].read("skills/own-a/SKILL.md") or ""))


def s05_push_rule():
    m = setup("s05")
    m["pc"].write("zshrc", "alias v2\n")
    manual_commit(m["pc"], "chore: zshrc")
    m["pc"].write("skills/own-a/SKILL.md", "own-a PC\n")
    result = sync(m["pc"])
    remote_has = "own-a PC" in out(m["pc"].repo, "show", "origin/main:skills/own-a/SKILL.md")
    check("05 push rule", "a commit outside skills is never pushed by sync", not result["pushed"] and result["held"] == 2 and not remote_has)
    check("05 push rule", "consequence: this machine's skill edits wait behind it", m["pc"].read("skills/own-a/SKILL.md") == "own-a PC\n" and not remote_has)
    git(m["pc"].repo, "push", "-q", "origin", "main")
    rounds(m)
    check("05 push rule", "after the owner pushes, everything converges", same_head(m))


def s06_blocked_states():
    m = setup("s06")
    pc = m["pc"]
    pc.write("skills/own-a/SKILL.md", "own-a PC\n")
    git(pc.repo, "checkout", "-q", "-b", "wip")
    before = pc.snapshot()
    result = sync(pc)
    check("06 blocked states", "on another branch: nothing committed, nothing touched", result["state"] == "blocked" and pc.snapshot() == before, result["why"])
    git(pc.repo, "checkout", "-q", "--detach", "main")
    before = pc.snapshot()
    result = sync(pc)
    check("06 blocked states", "detached HEAD: nothing touched", result["state"] == "blocked" and pc.snapshot() == before, result["why"])
    git(pc.repo, "checkout", "-q", "main")
    git(pc.repo, "branch", "--unset-upstream")
    result = sync(pc)
    check("06 blocked states", "no upstream: nothing touched", result["state"] == "blocked", result["why"])


def s07_offline():
    m = setup("s07")
    pc = m["pc"]
    real = out(pc.repo, "remote", "get-url", "origin")
    git(pc.repo, "remote", "set-url", "origin", str(ROOT / "s07" / "nowhere.git"))
    pc.write("skills/own-a/SKILL.md", "own-a offline\n")
    result = sync(pc)
    check("07 offline", "without network the state is offline, the edit is committed locally", result["state"] == "offline" and result["committed"] == ["own-a"])
    git(pc.repo, "remote", "set-url", "origin", real)
    rounds(m)
    check("07 offline", "back online it is pushed and arrives", m["devbox"].read("skills/own-a/SKILL.md") == "own-a offline\n")


def s08_two_at_once():
    m = setup("s08")
    m["pc"].write("skills/own-a/SKILL.md", "own-a PC\n")
    m["mac"].write("skills/own-b/SKILL.md", "own-b MAC\n")
    m["devbox"].write("skills/new-skill/SKILL.md", "from devbox\n")
    rounds(m, 3)
    check("08 three at once", "three machines editing different skills converge", same_head(m) and m["pc"].read("skills/new-skill/SKILL.md") == "from devbox\n")
    count = int(out(m["pc"].repo, "rev-list", "--count", "HEAD"))
    rounds(m, 2)
    check("08 three at once", "no merge ping-pong afterwards", count == int(out(m["pc"].repo, "rev-list", "--count", "HEAD")))
    check("08 three at once", "the new skill is linked on the pc", "new-skill" in m["pc"].state["links"])


def s09_delete_skill():
    m = setup("s09")
    shutil.rmtree(m["pc"].repo / "skills" / "own-b")
    m["pc"].settle()
    rounds(m)
    check("09 delete", "a skill deleted on one machine disappears everywhere, links included", m["devbox"].read("skills/own-b/SKILL.md") is None and "own-b" not in m["devbox"].state["links"])


def s10_local_edit_no_overlap():
    m = setup("s10")
    m["mac"].write("zshrc", "alias local wip\n")
    m["pc"].write("skills/own-a/SKILL.md", "own-a PC\n")
    sync(m["pc"])
    result = sync(m["mac"])
    check("10 unrelated local edit", "an uncommitted edit elsewhere does not stop the update and is kept", result["state"] == "ok" and m["mac"].read("skills/own-a/SKILL.md") == "own-a PC\n" and m["mac"].read("zshrc") == "alias local wip\n")


def s11_generated_files():
    m = setup("s11")
    dev, pc = m["devbox"], m["pc"]
    settings = dev.home / "settings.json"
    # an app rewrites the file on the devbox, with other formatting
    data = json.loads(settings.read_text())
    data["model"] = "sonnet"
    data["theme"] = "light"
    settings.write_text(json.dumps(data))
    (dev.home / "gitconfig").write_text("[user]\n  name = me\n[credential]\n  helper = gh\n")
    report = apply(dev)
    check("11 generated files", "an app edit with an unchanged template is kept", report["generated"].get("settings.json") == "app-edited, kept" and json.loads(settings.read_text())["model"] == "sonnet")
    pc.write("settings.template.json", json.dumps({"model": "opus", "env": {"TIMEOUT": "600000", "NEW": "1"}, "theme": "dim"}, indent=1))
    pc.write("gitconfig.template", "[user]\n  name = me\n[pull]\n  rebase = true\n")
    manual_commit(pc, "feat: settings")
    git(pc.repo, "push", "-q", "origin", "main")
    result = sync(dev)
    merged = json.loads(settings.read_text())
    check("11 generated files", "template change arrives on a machine whose file an app edited", merged["env"] == {"TIMEOUT": "600000", "NEW": "1"} and merged["model"] == "sonnet")
    check("11 generated files", "a key both changed keeps the app value and is reported", merged["theme"] == "light" and "theme" in str(result["applied"]["generated"]["settings.json"]))
    check("11 generated files", "a non-JSON file both changed is kept and reported as waiting", result["applied"]["generated"].get("gitconfig") == "kept, template update waiting" and "credential" in (dev.home / "gitconfig").read_text())
    again = apply(dev)
    check("11 generated files", "a second apply changes nothing and still reports the waiting file", json.loads(settings.read_text()) == merged and again["generated"].get("gitconfig") == "kept, template update waiting")
    sync(m["mac"])
    check("11 generated files", "a machine with untouched files just gets the new template", json.loads((m["mac"].home / "settings.json").read_text())["theme"] == "dim" and "rebase" in (m["mac"].home / "gitconfig").read_text())


def s12_apply_retry():
    m = setup("s12")
    dev = m["devbox"]
    (dev.home / "FAIL_STEP").write_text("x")
    m["pc"].write("skills/own-a/SKILL.md", "own-a PC\n")
    sync(m["pc"])
    first = sync(dev)
    second = sync(dev)
    check("12 failed step", "a failed step is retried on the next run although nothing new arrived", first["applied"]["failed"] == ["step"] and second["applied"] is not None)
    (dev.home / "FAIL_STEP").unlink()
    third = sync(dev)
    fourth = sync(dev)
    check("12 failed step", "once it passes, apply stops re-running", third["applied"]["failed"] == [] and fourth["applied"] is None)


def s13_push_race():
    m = setup("s13")
    m["pc"].write("skills/own-a/SKILL.md", "own-a PC\n")
    m["mac"].write("skills/own-b/SKILL.md", "own-b MAC\n")
    # the mac fetched, then the pc pushed before the mac's push
    git(m["mac"].repo, "fetch", "-q")
    sync(m["pc"])
    mac = m["mac"]
    specs = ["skills/own-b"]
    git(mac.repo, "add", "-A", "--", *specs)
    git(mac.repo, "-c", "commit.gpgsign=false", "commit", "-qm", "sync: skills from mac", "--", *specs)
    rejected = git(mac.repo, "push", "-q", "origin", "main", check=False).returncode != 0
    result = sync(mac)
    check("13 push race", "a rejected push is healed by the next run", rejected and result["pushed"] and result["state"] == "ok")


def s14_staged_file_stays_out():
    m = setup("s14")
    pc = m["pc"]
    pc.write("zshrc", "alias staged\n")
    git(pc.repo, "add", "zshrc")
    pc.write("skills/own-a/SKILL.md", "own-a PC\n")
    sync(pc)
    files = out(pc.repo, "show", "--format=", "--name-only", "HEAD").splitlines()
    check("14 staged file", "a staged file outside skills is not swept into the sync commit", files == ["skills/own-a/SKILL.md"] and "zshrc" in out(pc.repo, "diff", "--cached", "--name-only"))


def s15_upstream_deletes_edited_skill():
    m = setup("s15")
    shutil.rmtree(m["pc"].repo / "skills" / "own-b")
    m["pc"].settle()
    sync(m["pc"])
    m["mac"].write("skills/own-b/SKILL.md", "mac keeps editing own-b\n")
    result = sync(m["mac"])
    check("15 delete vs edit", "delete on one machine, edit on another: reported as a conflict, the edit survives", result["state"] == "conflict" and m["mac"].read("skills/own-b/SKILL.md") == "mac keeps editing own-b\n" and m["mac"].markers() == 0, result["why"])


def s16_hand_merge_is_held():
    m = setup("s16")
    pc, mac = m["pc"], m["mac"]
    pc.write("skills/own-a/SKILL.md", "own-a PC\n")
    sync(pc)
    mac.write("skills/own-b/SKILL.md", "own-b MAC\n")
    manual_commit(mac, "skill")
    git(mac.repo, "fetch", "-q")
    git(mac.repo, "merge", "--no-commit", "--no-ff", "@{u}")
    mac.write("zshrc", "alias changed inside the merge\n")
    manual_commit(mac, "merge by hand, with a zshrc change")
    result = sync(mac)
    check("16 hand-made merge", "a merge commit that also changes a file outside skills is not pushed", not result["pushed"] and result["held"] > 0 and "inside the merge" not in out(mac.repo, "show", "origin/main:zshrc"))


def s17_cut_off_runs():
    m = setup("s17")
    pc, mac, dev = m["pc"], m["mac"], m["devbox"]
    pc.write("skills/own-a/SKILL.md", "own-a PC\n")
    git(pc.repo, "add", "-A", "--", "skills")
    git(pc.repo, "-c", "commit.gpgsign=false", "commit", "-qm", "sync: skills from pc", "--", "skills")
    check("17 cut-off runs", "cut off after the commit: the next run pushes it", sync(pc)["pushed"])
    git(dev.repo, "fetch", "-q")
    git(dev.repo, "merge", "-q", "--ff-only", "@{u}")
    result = sync(dev)
    check("17 cut-off runs", "cut off after the update, before apply: the next run applies", result["applied"] is not None)
    mac.write("skills/own-b/SKILL.md", "own-b MAC\n")
    result = sync(mac)
    parents = len(out(mac.repo, "rev-list", "--parents", "-n", "1", "HEAD").split()) - 1
    check("17 cut-off runs", "sync's own merge never opens a merge in the working tree", result["state"] == "ok" and parents == 2 and not (mac.repo / ".git" / "MERGE_HEAD").exists())


SCENARIOS = [s01_edit_travels, s02_quiet_period, s03_copied_skills, s04_conflict_and_resolution, s05_push_rule, s06_blocked_states,
             s07_offline, s08_two_at_once, s09_delete_skill, s10_local_edit_no_overlap, s11_generated_files, s12_apply_retry,
             s13_push_race, s14_staged_file_stays_out, s15_upstream_deletes_edited_skill, s16_hand_merge_is_held, s17_cut_off_runs]


# ---- found by the GPT Sol review; each failed before the rules were corrected ----


def s18_copied_commit_held():
    pc = setup("s18")["pc"]
    pc.write("skills/copied/SKILL.md", "locally committed copied skill\n")
    manual_commit(pc, "wip: copied skill")
    result = sync(pc)
    check("18 copied commit", "a hand-made commit to a copied skill is not pushed by sync", not result["pushed"] and result["held"] == 1)


def s19_ownership_changes_upstream():
    m = setup("s19")
    pc, mac = m["pc"], m["mac"]
    pc.write("skills/own-a/SKILL.md", "local edit before the manifest changed\n")
    mac.write(MANIFEST, json.dumps(["copied", "own-a"]))
    manual_commit(mac, "chore: mark own-a copied")
    git(mac.repo, "push", "-q", "origin", "main")
    result = sync(pc)
    check("19 manifest changes", "a skill that upstream has just listed as copied is not pushed", not result["pushed"] and "local edit" not in out(pc.repo, "show", "origin/main:skills/own-a/SKILL.md"))


def s20_staged_version_kept():
    pc = setup("s20")["pc"]
    path = "skills/own-a/SKILL.md"
    pc.write(path, "staged version\n")
    git(pc.repo, "add", "--", path)
    pc.write(path, "unfinished second version\n")
    result = sync(pc)
    check("20 staged version", "a skill with a staged version is left alone", out(pc.repo, "show", f":{path}") == "staged version" and result["committed"] == [])


def s21_fresh_deletion_waits():
    pc = setup("s21")["pc"]
    (pc.repo / "skills/own-b/SKILL.md").unlink()
    first = sync(pc)
    still_there = git(pc.repo, "cat-file", "-e", "origin/main:skills/own-b/SKILL.md", check=False).returncode == 0
    check("21 fresh deletion", "a deletion made seconds ago is not committed", still_there and first["committed"] == [])
    pc.settle()
    second = sync(pc)
    check("21 fresh deletion", "once quiet, the deletion is committed and pushed", second["committed"] == ["own-b"] and second["pushed"])


def s22_path_collision():
    m = setup("s22")
    pc, mac = m["pc"], m["mac"]
    mac.write("newcfg", "untracked file\n")
    pc.write("newcfg/settings.json", "{}\n")
    manual_commit(pc, "feat: add config directory")
    git(pc.repo, "push", "-q", "origin", "main")
    before = mac.snapshot()
    result = sync(mac)
    check("22 path collision", "git refusing the update is recorded as blocked, tree untouched", result["state"] == "blocked" and mac.state["sync"]["state"] == "blocked" and mac.snapshot() == before, result["why"][:90])


def s23_push_keeps_failing():
    pc = setup("s23")["pc"]
    git(pc.repo, "remote", "set-url", "--push", "origin", str(pc.repo.parent / "missing.git"))
    pc.write("skills/own-a/SKILL.md", "cannot publish\n")
    for _ in range(3):
        result = sync(pc)
    check("23 push keeps failing", "a push that keeps failing is not recorded as ok", result["state"] == "push-failed")


def s24_draft_template():
    pc = setup("s24")["pc"]
    pc.write("settings.template.json", json.dumps({"model": "draft"}), age=0)
    pc.write("skills/own-a/SKILL.md", "own skill edit\n")
    result = sync(pc)
    live = json.loads((pc.home / "settings.json").read_text())["model"]
    check("24 draft template", "a timer run does not render a template with uncommitted changes", live == "opus" and "uncommitted" in result["applied"]["generated"]["settings.json"])
    report = apply(pc)
    check("24 draft template", "a run from the terminal does render it", json.loads((pc.home / "settings.json").read_text())["model"] == "draft", str(report["generated"]))


def s25_broken_live_json():
    m = setup("s25")
    pc, mac = m["pc"], m["mac"]
    live = mac.home / "settings.json"
    live.write_text('{"model":', encoding="utf-8")
    pc.write("settings.template.json", json.dumps({"model": "updated"}))
    manual_commit(pc, "feat: update template")
    git(pc.repo, "push", "-q", "origin", "main")
    sync(mac)
    check("25 broken live JSON", "a half-written settings file is kept and the failure is recorded", live.read_text() == '{"model":' and mac.state["apply_failed"])
    live.write_text(json.dumps({"model": "opus", "env": {"TIMEOUT": "120000"}, "theme": "dark"}))
    again = sync(mac)
    check("25 broken live JSON", "once the file is valid again the next run applies the template", again["applied"] is not None and json.loads(live.read_text())["model"] == "updated")


def s26_json_types():
    pc = setup("s26")["pc"]
    target = pc.home / "settings.json"
    pc.write("settings.template.json", '{"value": 1}')
    apply(pc)
    target.write_text('{"value": true}', encoding="utf-8")
    pc.write("settings.template.json", '{"value": 2}')
    apply(pc)
    check("26 JSON types", "true and 1 are different values: the app's true survives", json.loads(target.read_text())["value"] is True)


SCENARIOS += [s18_copied_commit_held, s19_ownership_changes_upstream, s20_staged_version_kept, s21_fresh_deletion_waits, s22_path_collision,
              s23_push_keeps_failing, s24_draft_template, s25_broken_live_json, s26_json_types]


def s27_busy_index():
    pc = setup("s27")["pc"]
    pc.write("skills/own-a/SKILL.md", "edited while another git command runs\n")
    lock = pc.repo / ".git" / "index.lock"
    lock.write_text("")
    before = pc.snapshot()
    result = sync(pc)
    check("27 busy index", "git being busy is saved as an error, never as ok, and nothing changes", result["state"] == "error" and pc.state["sync"]["state"] == "error" and pc.snapshot() == before, result["why"][:80])
    lock.unlink()
    again = sync(pc)
    check("27 busy index", "the next run goes through", again["state"] == "ok" and again["pushed"])


def s28_draft_config():
    m = setup("s28")
    pc, mac = m["pc"], m["mac"]
    pc.write("config.yaml", "install: [half written", age=0)
    mac.write("settings.template.json", json.dumps({"model": "updated", "env": {"TIMEOUT": "120000"}, "theme": "dark"}, indent=1))
    manual_commit(mac, "feat: model")
    git(mac.repo, "push", "-q", "origin", "main")
    result = sync(pc)
    live = lambda: json.loads((pc.home / "settings.json").read_text())["model"]
    check("28 draft config", "while a config file is half edited, a timer run renders nothing", live() == "opus" and "config.yaml" in result["applied"]["generated"]["settings.json"])
    (pc.repo / "config.yaml").unlink()
    again = sync(pc)
    check("28 draft config", "once the edit is gone, the next run catches up although nothing new arrived", again["applied"] is not None and live() == "updated")


SCENARIOS += [s27_busy_index, s28_draft_config]


# ---- a repo that `aqt-rig new` made and nobody pushed --------------------------


def s29_local_only():
    pc = setup("s29")["pc"]
    git(pc.repo, "remote", "remove", "origin")
    pc.write("skills/own-a/SKILL.md", "own-a local only\n")
    result = sync(pc)
    check("29 local only", "without a remote, own skills are committed and applied, and the run is ok", result["state"] == "ok" and result["local_only"] and result["committed"] == ["own-a"] and not result["pushed"] and result["held"] == 0 and result["applied"] is not None)
    before = pc.head()
    again = sync(pc)
    check("29 local only", "the next run commits and applies nothing", again["state"] == "ok" and pc.head() == before and again["applied"] is None)
    git(pc.repo, "checkout", "-q", "-b", "wip")
    result = sync(pc)
    check("29 local only", "on another branch it is still blocked", result["state"] == "blocked", result["why"])
    git(pc.repo, "checkout", "-q", "main")
    git(pc.repo, "remote", "add", "origin", str(ROOT / "s29" / "remote.git"))
    result = sync(pc)
    check("29 local only", "a remote without an upstream blocks again", result["state"] == "blocked", result["why"])
    shutil.rmtree(pc.repo / ".git", onexc=lambda _f, path, _e: (os.chmod(path, 0o700), os.unlink(path)))
    git(pc.repo, "init", "-q")
    pc.settle()
    result = sync(pc)
    check("29 local only", "before the first commit, sync commits nothing and the run is ok", result["state"] == "ok" and result["committed"] == [] and pc.head() == "")


SCENARIOS += [s29_local_only]


# ---- a lock file that apply rebuilt and nobody committed ---------------------------


def s30_rebuilt_lock_in_the_way():
    machines = setup("s30")
    pc, mac = machines["pc"], machines["mac"]
    pc.write(SOURCE, "profiles v1\n")
    (pc.repo / LOCK).write_text(built_lock(pc.repo))
    manual_commit(pc, "feat: rig.ts and its lock file")
    git(pc.repo, "push", "-q", "origin", "main")
    sync(mac)

    def rebuilt_on_mac():
        # The commit left the lock file stale, as a merge that kept one side does, and an apply
        # at a terminal rebuilt it without a commit.
        mac.write(SOURCE, mac.read(SOURCE) + "edited\n")
        manual_commit(mac, "feat: rig.ts without a build")
        git(mac.repo, "push", "-q", "origin", "main")
        (mac.repo / LOCK).write_text(built_lock(mac.repo))

    def incoming_lock_change():
        git(pc.repo, "pull", "-q", "--ff-only")
        pc.write(SOURCE, pc.read(SOURCE) + "from pc\n")
        (pc.repo / LOCK).write_text(built_lock(pc.repo))
        manual_commit(pc, "feat: rig.ts and its lock file from pc")
        git(pc.repo, "push", "-q", "origin", "main")

    rebuilt_on_mac()
    incoming_lock_change()
    result = sync(mac)
    check("30 rebuilt lock", "a fresh, unstaged lock file in the way is put back and the update goes ahead", result["state"] == "ok" and result.get("restored") == LOCK and mac.read(SOURCE).endswith("from pc\n"), result["why"])
    check("30 rebuilt lock", "the lock file is HEAD's afterwards", out(mac.repo, "status", "--porcelain", "--", LOCK) == "")

    rebuilt_on_mac()
    git(mac.repo, "add", LOCK)
    incoming_lock_change()
    result = sync(mac)
    check("30 rebuilt lock", "a staged lock file stays and blocks", result["state"] == "blocked" and LOCK in result["why"], result["why"])
    git(mac.repo, "reset", "-q", "--", LOCK)

    (mac.repo / LOCK).write_text("built from something else\n")
    result = sync(mac)
    check("30 rebuilt lock", "a stale lock file stays and blocks", result["state"] == "blocked" and LOCK in result["why"], result["why"])

    (mac.repo / LOCK).write_text(built_lock(mac.repo))
    mac.write("zshrc", "alias mac edit\n")
    git(pc.repo, "pull", "-q", "--ff-only")
    pc.write("zshrc", "alias pc edit\n")
    manual_commit(pc, "feat: zshrc from pc")
    git(pc.repo, "push", "-q", "origin", "main")
    result = sync(mac)
    check("30 rebuilt lock", "with another local edit in the way, sync blocks and leaves the lock file alone", result["state"] == "blocked" and (mac.repo / LOCK).read_text() == built_lock(mac.repo), result["why"])

    git(mac.repo, "checkout", "-q", "--", "zshrc", LOCK)
    git(mac.repo, "pull", "-q", "--ff-only")
    git(mac.repo, "rm", "-q", "--cached", LOCK)
    git(mac.repo, "-c", "commit.gpgsign=false", "commit", "-qm", "chore: stop tracking the lock file")
    git(mac.repo, "push", "-q", "origin", "main")
    (mac.repo / LOCK).write_text(built_lock(mac.repo))
    git(pc.repo, "pull", "-q", "--ff-only")
    pc.write(SOURCE, pc.read(SOURCE) + "tracked again\n")
    (pc.repo / LOCK).write_text(built_lock(pc.repo))
    git(pc.repo, "add", "-f", SOURCE, LOCK)
    git(pc.repo, "-c", "commit.gpgsign=false", "commit", "-qm", "chore: track the lock file again")
    git(pc.repo, "push", "-q", "origin", "main")
    result = sync(mac)
    check("30 rebuilt lock", "an untracked lock file in the way stays and blocks", result["state"] == "blocked" and (mac.repo / LOCK).exists(), result["why"])


SCENARIOS += [s30_rebuilt_lock_in_the_way]


# ---- lock: local, where each machine builds its own lock file ----------------------


def s31_local_lock():
    machines = setup("s31")
    pc, mac, dev = machines["pc"], machines["mac"], machines["devbox"]
    (dev.home / "NO_RUNTIME").write_text("")
    pc.write("rig.yaml", "config: ts\nlock: local\n")
    pc.write(".gitignore", ".rig/\n")
    pc.write(SOURCE, "profile line 1\n\n\n\nprofile line 5\n")
    pc.write(MODULE, "module v1\n")
    manual_commit(pc, "feat: rig.ts with lock: local")
    git(pc.repo, "push", "-q", "origin", "main")
    for machine in (pc, mac):
        sync(machine)
    check("31 local lock", "a machine with a runtime builds its own lock file and applies", mac.read(LOCAL_LOCK) == built_lock(mac.repo) and not mac.state.get("apply_pending"))
    check("31 local lock", "the lock file is never tracked", out(pc.repo, "ls-files", LOCAL_LOCK, LOCK) == "")

    pc.write(SOURCE, "profile line 1 from pc\n\n\n\nprofile line 5\n")
    manual_commit(pc, "feat: rig.ts on pc")
    git(pc.repo, "push", "-q", "origin", "main")
    mac.write(MODULE, "module v2 from mac\n")
    manual_commit(mac, "feat: module on mac")
    result = sync(mac)
    check("31 local lock", "config edits on two machines merge with plain git", result["state"] == "ok" and "from pc" in mac.read(SOURCE) and "from mac" in mac.read(MODULE), result["why"])
    check("31 local lock", "the merged sources are built and applied", mac.read(LOCAL_LOCK) == built_lock(mac.repo) and result["applied"] is not None and "held" not in result["applied"])
    git(mac.repo, "push", "-q", "origin", "main")
    result = sync(pc)
    check("31 local lock", "the other machine takes the merge and builds the same lock file", pc.read(LOCAL_LOCK) == mac.read(LOCAL_LOCK) == built_lock(pc.repo) and "held" not in (result["applied"] or {}))

    result = sync(dev)
    check("31 local lock", "without a runtime the apply holds back with the reason and applies nothing", result["applied"] is not None and "could not be built" in result["applied"].get("held", "") and result["applied"]["generated"] == {} and dev.state.get("apply_pending"))
    again = sync(dev)
    check("31 local lock", "every sync tries the build again", again["applied"] is not None and "held" in again["applied"])
    (dev.home / "NO_RUNTIME").unlink()
    sync(dev)
    check("31 local lock", "once a runtime is there, the next sync builds and applies", dev.read(LOCAL_LOCK) == built_lock(dev.repo) and not dev.state.get("apply_pending"))

    sync(mac)
    (mac.repo / LOCAL_LOCK).unlink()
    result = sync(mac)
    check("31 local lock", "a local lock file that is gone makes the next sync apply and build it", result["applied"] is not None and mac.read(LOCAL_LOCK) == built_lock(mac.repo))

    stale = mac.read(LOCAL_LOCK)
    mac.write(MODULE, "module v3 half edited\n")
    pc.write(SOURCE, "profile line 1 from pc again\n\n\n\nprofile line 5\n")
    manual_commit(pc, "feat: rig.ts on pc again")
    git(pc.repo, "push", "-q", "origin", "main")
    result = sync(mac)
    check("31 local lock", "an uncommitted edit of the TypeScript holds back without a build", mac.read(LOCAL_LOCK) == stale and result["applied"] is not None and mac.state.get("apply_pending"))


SCENARIOS += [s31_local_lock]

if __name__ == "__main__":
    wanted = sys.argv[1:]
    for scenario in SCENARIOS:
        if wanted and not any(w in scenario.__name__ for w in wanted):
            continue
        try:
            scenario()
        except Exception as error:  # a crash is a finding too
            check(scenario.__name__, "ran to the end", False, f"{type(error).__name__}: {error}")
    width = max(len(p) for _, p, _, _ in RESULTS)
    for name, promise, ok, detail in RESULTS:
        print(f"{'PASS' if ok else 'FAIL'}  {name:26} {promise:{width}}  {detail if not ok or 'blocked' in promise or 'conflict' in promise else ''}".rstrip())
    failed = [r for r in RESULTS if not r[2]]
    print(f"\n{len(RESULTS) - len(failed)} of {len(RESULTS)} checks pass")
    sys.exit(1 if failed else 0)
