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
SOURCE = "rig.ts"
# A module rig.ts imports.
MODULE = "mods.ts"
# The module whose m.json and m.text calls declare the generated files, modelled as JSON:
# {"files": {target: content}, "when": {target: [NAME, literal, content]}, "steps": {NAME: value}},
# where a file under "when" holds only on a machine whose NAME is literal, and each step, which
# comes before the files, writes its NAME into .env.local when the machine has no value for it.
# "links": {target: [NAME, literal, source]} declares a link target once, under m.when when NAME
# is set.
DECLARED = "common/rig.ts"
SETTINGS = {"model": "opus", "env": {"TIMEOUT": "120000"}, "theme": "dark"}
GITCONFIG = "[user]\n  name = me\n"
# The machine's own values, which git ignores.
LOCAL = ".env.local"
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
    declare(pc)
    pc.write("zshrc", "alias v1\n")
    pc.write(".gitignore", f"{LOCAL}\n")
    git(pc.repo, "add", "-A")
    git(pc.repo, "-c", "commit.gpgsign=false", "commit", "-qm", "base")
    git(pc.repo, "push", "-q", "origin", "main")
    for other in ("mac", "devbox"):
        git(base, "clone", "-q", "remote.git", str(machines[other].repo))
    for machine in machines.values():
        apply(machine)
    return machines


def declare(machine: Machine, settings: dict = SETTINGS, gitconfig: str = GITCONFIG, when: dict | None = None, age: int = QUIET * 2, steps: dict | None = None, links: dict | None = None, more: dict | None = None, synced: list | None = None, tools: list | None = None) -> None:
    """synced lists the sources of links marked sync: true; tools the steps that install a file in the home folder and have an undo, each as name, or name=file for a step that installs a file of another name."""
    files = {"settings.json": json.dumps(settings, indent=1), "gitconfig": gitconfig, **{target: json.dumps(doc) for target, doc in (more or {}).items()}}
    machine.write(DECLARED, json.dumps({"files": files, "when": when or {}, "steps": steps or {}, "links": links or {}, "synced": synced or [], "tools": tools or []}, indent=1), age=age)


def set_value(machine: Machine, name: str, value: str) -> None:
    (machine.repo / LOCAL).write_text(f"{name}={value}\n", encoding="utf-8")


def values(machine: Machine) -> dict[str, str]:
    local = machine.repo / LOCAL
    lines = local.read_text(encoding="utf-8").splitlines() if local.exists() else []
    return dict(line.split("=", 1) for line in lines if "=" in line)


def manual_commit(machine: Machine, message: str) -> None:
    git(machine.repo, "add", "-A")
    git(machine.repo, "-c", "commit.gpgsign=false", "commit", "-qm", message)


# ---- apply -----------------------------------------------------------------

# Everything apply reads to decide what a machine gets.
INPUTS = {DECLARED, "rig.yaml", SOURCE, MODULE}
MISSING = object()
def declared_of(repo: Path) -> dict:
    file = repo / DECLARED
    return json.loads(file.read_text(encoding="utf-8")) if file.exists() else {}


def leaves(value, path: tuple = ()) -> dict:
    """The leaves of a value by the keys that lead to them: anything that is not an object."""
    if not isinstance(value, dict):
        return {path: value}
    out: dict = {}
    for key, child in value.items():
        out.update(leaves(child, (*path, key)))
    return out


def at(tree, path: tuple):
    for key in path:
        if not isinstance(tree, dict) or key not in tree:
            return MISSING
        tree = tree[key]
    return tree


def put(tree: dict, path: tuple, value) -> None:
    """Sets a leaf, or removes it for MISSING with the objects the removal leaves empty."""
    if value is MISSING:
        if not isinstance(at(tree, path[:-1]), dict):
            return
        at(tree, path[:-1]).pop(path[-1], None)
        for depth in range(len(path) - 1, 0, -1):
            if at(tree, path[:depth]) == {}:
                at(tree, path[: depth - 1]).pop(path[depth - 1])
        return
    for key in path[:-1]:
        if not isinstance(tree.get(key), dict):
            tree[key] = {}
        tree = tree[key]
    tree[path[-1]] = value


def same_value(a, b) -> bool:
    return (a is MISSING) == (b is MISSING) and (a is MISSING or canonical(a) == canonical(b))


def in_the_way(tree, path: tuple) -> bool:
    """Whether an object that holds anything stands at the path, or a value that is not an object on the way."""
    for key in path:
        if not isinstance(tree, dict):
            return True
        if key not in tree:
            return False
        tree = tree[key]
    return isinstance(tree, dict) and tree != {}


RELEASE = object()


def decide_leaf(record: tuple | None, live, want, overwrite: bool, gone: bool = False) -> tuple:
    """The undo rule of internal/engine for one leaf of a file, unattended. record is (before, base)
    or None. Returns what to write (MISSING to remove, None for nothing), the record after (None
    when dropped) and why a value is kept, or ""."""

    same = same_value
    if want is not RELEASE:
        if same(live, want):
            return None, (live, live) if record is None else (record[0], want), ""
        if record is None:
            if live is MISSING:
                return want, (MISSING, want), ""
            if overwrite:
                return want, (live, want), ""
            return None, None, "own"
        before, base = record
        if same(live, base):
            return want, (before, want), ""
        untouched = same(before, base) and not gone
        kept = (live, live) if untouched else record
        if same(want, base):
            return (want, (kept[0], want), "") if overwrite else (None, record, "app")
        if overwrite:
            return want, (kept[0], want), ""
        return None, record, "own" if untouched else "both"
    before, base = record
    if same(live, base):
        return (None, None, "") if same(live, before) else (before, None, "")
    if same(live, before) or same(before, base):
        return None, None, ""
    return None, None, "since"


def decide(records: list, live: dict, desired: dict, overwrite: bool = False, gone: bool = False) -> tuple[dict, list, dict]:
    """K. The undo rule of internal/engine, leaf by leaf, for every leaf the records or the profile
    name; the app's other keys are never touched. records is a list of [path, before, base], with
    a missing before or base for nothing. Returns the file after, the new records and the kept
    leaves with why: "app" when the app changed what aqt-rig wrote, "own" when the file holds its
    own value, "both" when the app and the profile changed it, "since" when the app changed a
    leaf the profile no longer sets, which stays, and "way" when the app's keys are in the way of
    the leaf, which even --overwrite never removes. gone says the whole file does not exist: it is
    written as with overwrite, and a record keeps its before. Unattended, so no yes is given."""
    after, kept = json.loads(json.dumps(live)), {}
    held = {tuple(r["path"]): (r.get("before", MISSING), r.get("base", MISSING)) for r in records}
    want = leaves(desired)
    # Leaves no longer declared go first, so a leaf that becomes an object, or the reverse, finds its place free.
    for path in [p for p in held if p not in want] + list(want):
        if path in want and in_the_way(after, path):
            kept[".".join(path)] = "way"
            continue
        write, record, why = decide_leaf(held.get(path), at(after, path), want.get(path, RELEASE), overwrite, gone)
        if write is not None:
            put(after, path, write)
        if record is None:
            held.pop(path, None)
        else:
            held[path] = record
        if why:
            kept[".".join(path)] = why
    saved = [{"path": list(path), **({} if before is MISSING else {"before": before}), **({} if base is MISSING else {"base": base})} for path, (before, base) in held.items()]
    return after, saved, kept


def canonical(value) -> str:
    """Python treats true and 1 as equal; JSON does not."""
    return json.dumps(value, sort_keys=True)


def builds(repo: Path) -> bool:
    """Whether the repo has a rig.ts to build; the scenarios about other rules leave it out."""
    return (repo / SOURCE).exists()


def tool_name(spec: str) -> str:
    return spec.split("=")[0]


def tool_file(spec: str) -> str:
    return spec.split("=")[-1]


def apply(machine: Machine, unattended: bool = False, overwrite: tuple = ()) -> dict:
    report: dict = {"generated": {}, "failed": [], "waiting": [], "undone": [], "undo_waiting": []}
    bases = dict(machine.state.get("bases", {}))
    records = dict(machine.state.get("records", {}))
    # The record of the file itself: a file written key by key that was absent before aqt-rig first wrote it.
    created = set(machine.state.get("created", []))
    drafts = sorted(dirty_paths(machine) & INPUTS) if unattended else []
    if builds(machine.repo) and not drafts and (machine.home / "BUILD_FAILS").exists():
        # N. Every apply runs rig.ts. One that does not build applies nothing, and sync records it as a config that is not valid.
        machine.save(applied_head=machine.head(), apply_failed=True)
        raise RuntimeError("config-invalid: rig.ts does not build: it ran out of time")
    declared = json.loads((machine.repo / DECLARED).read_text(encoding="utf-8"))
    files = dict(declared["files"])
    profile = (machine.home / "PROFILE").read_text().strip() if (machine.home / "PROFILE").exists() else ""
    files.update({target: json.dumps(doc) for target, doc in declared.get("profiles", {}).get(profile, {}).items()})
    listed = machine.repo / OPTIONAL
    optional = listed.read_text(encoding="utf-8").split() if listed.exists() else []
    # M. The values are read once, before the first call, and every condition is decided then, so a value a step writes decides it on the next run.
    known = values(machine)
    for name, value in declared.get("steps", {}).items():
        if not drafts and name not in known:
            set_value(machine, name, value)
    for target, (name, literal, content) in declared["when"].items():
        value = known.get(name)
        if drafts:
            files[target] = content
        elif value is None and name in optional:
            # M. A condition on an optional value left unset does not hold: no machine waits for a value it may leave out.
            report["generated"][target] = f"skipped, since {name} is {literal} does not hold here"
        elif value is None:
            # M. A condition that needs a value this machine does not have waits, like a file that waits for values.
            report["generated"][target] = f"waits for {name}"
            report["waiting"].append(target)
        elif value != literal:
            # M. A file whose condition does not hold here is skipped, and nothing fails.
            report["generated"][target] = f"skipped, since {name} is {literal} does not hold here"
        else:
            files[target] = content
    # A file the plan no longer declares at all, by a removed line or another profile, is decided with nothing wanted: aqt-rig gives back what it wrote there.
    released = {} if drafts else {target: "{}" for target in records if target not in files}
    def settle(target: str, rendered: str) -> None:
        if drafts:
            report["generated"][target] = f"skipped, config has uncommitted changes: {', '.join(drafts)}"
            return
        dest = machine.home / target
        disk = dest.read_text(encoding="utf-8") if dest.exists() else None
        base = bases.get(target)
        if target.endswith(".json"):
            # K. A file written key by key: each leaf is decided on its own, so the app keeps its keys.
            try:
                live = json.loads(disk) if disk is not None else {}
            except json.JSONDecodeError as error:
                # G. A file that does not parse is kept; the problem is recorded and retried.
                report["generated"][target] = f"kept, not valid JSON: {error.msg}"
                report["failed"].append(target)
                return
            if disk is None and target in released:
                records.pop(target, None)
                return
            if disk is None and not records.get(target):
                created.add(target)
            # A target that does not exist is created from what the profile wants, whatever the records say.
            after, records[target], kept = decide(records.get(target, []), live, json.loads(rendered), target in overwrite or disk is None, disk is None)
            if not records[target]:
                del records[target]
                if target in created and after == {} and disk is not None and canonical(after) != canonical(live):
                    # Every key aqt-rig wrote is given back and nothing else is in the file it created.
                    created.discard(target)
                    dest.unlink()
                    report["generated"][target] = "removed"
                    return
                created.discard(target)
            status = []
            if disk is None or canonical(after) != canonical(live):
                dest.write_text(json.dumps(after, indent=1), encoding="utf-8", newline="\n")
                status.append("written")
            if kept:
                status.append("kept " + ", ".join(f"{path} ({why})" for path, why in kept.items()))
            if status:
                report["generated"][target] = "; ".join(status)
            return
        if disk is None or (base is not None and disk == base):
            if disk is None or disk != rendered:
                dest.write_text(rendered, encoding="utf-8", newline="\n")
                report["generated"][target] = "written"
            bases[target] = rendered
        elif disk == rendered:
            bases[target] = rendered
        elif base is not None and rendered == base:
            report["generated"][target] = "app-edited, kept"
        else:
            report["generated"][target] = "kept, update waiting"

    # K. A target the profile declares as a link now: the record of the file it was is settled first, before the link is made.
    for target in [t for t in released if t in declared.get("links", {})]:
        settle(target, released.pop(target))
    made = list(machine.state.get("made", []))
    for target, (name, literal, source) in ({} if drafts else declared.get("links", {})).items():
        # L. A profile declares a link target once; the build refuses a second m.link for it.
        value = known.get(name) if name else literal
        dest = machine.home / target
        if value is None and name not in optional:
            # L. A link whose condition cannot be decided waits, and a link made for it stays.
            report["waiting"].append(target)
        elif value == literal:
            if not dest.is_symlink():
                dest.symlink_to(machine.repo / source)
            made = sorted(set(made) | {target})
        else:
            # L. A link whose condition does not hold is removed, as one the profile no longer declares.
            if target in made and dest.is_symlink():
                dest.unlink()
            made = [t for t in made if t != target]
    for target, rendered in {**files, **released}.items():
        settle(target, rendered)
    installed = list(machine.state.get("installed", []))
    if not drafts:
        tools = declared.get("tools", [])
        names = {tool_name(t) for t in tools}
        # S. A record whose name is gone is the step it was renamed to: the one declared step of another name and no record that installs the same thing, when no other such record matches that step. Nothing runs for it.
        orphans = [t for t in installed if tool_name(t) not in names]
        free = [t for t in tools if tool_name(t) not in {tool_name(i) for i in installed}]
        for old in orphans:
            matches = [t for t in free if tool_file(t) == tool_file(old)]
            if len(matches) == 1 and [o for o in orphans if tool_file(o) == tool_file(matches[0])] == [old]:
                installed[installed.index(old)] = matches[0]
        # S. A step that aqt-rig ran and that the plan no longer declares is undone, latest first, before the calls; a failed undo keeps its record for the next run.
        # An unattended run undoes nothing: an uninstall cannot be reversed, so it waits with its record for apply run by hand, and sync does not apply again for it.
        for spec in reversed([t for t in installed if tool_name(t) not in names]):
            if unattended:
                report["undo_waiting"].append(tool_name(spec))
                continue
            if (machine.home / "UNDO_FAILS").exists():
                report["failed"].append(f"undo {tool_name(spec)}")
                continue
            (machine.home / tool_file(spec)).unlink(missing_ok=True)
            installed.remove(spec)
            report["undone"].append(tool_name(spec))
        for spec in tools:
            # S. Only a step whose run aqt-rig ran is recorded: what was there before is the owner's, and is never undone.
            if not (machine.home / tool_file(spec)).exists():
                (machine.home / tool_file(spec)).write_text("installed\n")
                installed = [t for t in installed if tool_name(t) != tool_name(spec)] + [spec]
    links = sorted(p.name for p in (machine.repo / SCOPE).iterdir() if p.is_dir()) if (machine.repo / SCOPE).is_dir() else []
    if (machine.home / "FAIL_STEP").exists():
        report["failed"].append("step")
    machine.save(bases=bases, records=records, created=sorted(created), links=links, made=made, installed=installed, applied_head=machine.head(), apply_failed=bool(report["failed"]), apply_pending=bool(drafts), apply_waiting=bool(report["waiting"]))
    return report


# ---- sync ------------------------------------------------------------------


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


def marks(declared: dict) -> list[str]:
    """T. The repo paths links mark with sync: true. The build refuses a path inside another marked
    path, so sync marks neither."""
    listed = set(declared.get("synced", []))

    def inside(a: str, b: str) -> bool:
        return a.startswith(b + "/")

    return sorted(path for path in listed if not any(inside(path, other) or inside(other, path) for other in listed))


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

    # 1. commit own skills and the repo files calls mark with sync: true that have been quiet
    now = time.time()
    declared = declared_of(repo)
    marked = marks(declared)
    quiet = {path: not (repo / path).exists() or now - (repo / path).stat().st_mtime >= QUIET for path in marked}
    manifest = set(json.loads((repo / MANIFEST).read_text())) if (repo / MANIFEST).exists() else set()
    changed: dict[str, list[str]] = {}
    files_ready: list[str] = []
    for path in dirty_paths(machine):
        parts = path.split("/")
        owner = next((m for m in marked if path == m or path.startswith(m.rstrip("/") + "/")), None)
        if owner is not None:
            staged = out(repo, "diff", "--cached", "--name-only", "--", owner)
            if quiet[owner] and not staged:
                files_ready.append(owner)
            else:
                result["waiting"].append(path)
        elif parts[0] == SCOPE and len(parts) > 1:
            changed.setdefault(parts[1], []).append(path)
        else:
            result["waiting"].append(path)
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
    if machine.head():
        # One commit per marked file, limited to it.
        for path in sorted(set(files_ready)):
            git(repo, "add", "-A", "--", path)
            git(repo, "-c", "commit.gpgsign=false", "commit", "-q", "-m", f"sync: {path} from {machine.name}", "--", path)
            result["committed"].append(path)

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
            if any(path == m or path.startswith(m.rstrip("/") + "/") for m in marked):
                return True
            return parts[0] == SCOPE and len(parts) > 1 and parts[1] not in manifest_now

        if all(own_skill(p) for p in touched):
            pushed = git(repo, "push", "-q", "origin", "main", check=False).returncode == 0
            result["pushed"] = pushed
            if not pushed:
                result.update(state="push-failed", why="push rejected, retried next run")
        else:
            result["held"] = unpushed

    # 5. apply when the checkout moved or a step failed last time
    if machine.state.get("applied_head") != machine.head() or machine.state.get("apply_failed") or machine.state.get("apply_pending") or machine.state.get("apply_waiting"):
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
    check("11 generated files", "an app edit with an unchanged declaration is kept", "model (app)" in report["generated"].get("settings.json", "") and json.loads(settings.read_text())["model"] == "sonnet")
    declare(pc, {"model": "opus", "env": {"TIMEOUT": "600000", "NEW": "1"}, "theme": "dim"}, "[user]\n  name = me\n[pull]\n  rebase = true\n")
    manual_commit(pc, "feat: settings")
    git(pc.repo, "push", "-q", "origin", "main")
    result = sync(dev)
    merged = json.loads(settings.read_text())
    check("11 generated files", "a changed declaration arrives on a machine whose file an app edited", merged["env"] == {"TIMEOUT": "600000", "NEW": "1"} and merged["model"] == "sonnet")
    check("11 generated files", "a key both changed keeps the app value and is reported", merged["theme"] == "light" and "theme (both)" in str(result["applied"]["generated"]["settings.json"]))
    check("11 generated files", "a non-JSON file both changed is kept and reported as waiting", result["applied"]["generated"].get("gitconfig") == "kept, update waiting" and "credential" in (dev.home / "gitconfig").read_text())
    again = apply(dev)
    check("11 generated files", "a second apply changes nothing and still reports the waiting file", json.loads(settings.read_text()) == merged and again["generated"].get("gitconfig") == "kept, update waiting")
    sync(m["mac"])
    check("11 generated files", "a machine with untouched files just gets the new content", json.loads((m["mac"].home / "settings.json").read_text())["theme"] == "dim" and "rebase" in (m["mac"].home / "gitconfig").read_text())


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


def s24_draft_declaration():
    pc = setup("s24")["pc"]
    declare(pc, {"model": "draft"}, age=0)
    pc.write("skills/own-a/SKILL.md", "own skill edit\n")
    result = sync(pc)
    live = json.loads((pc.home / "settings.json").read_text())["model"]
    check("24 draft declaration", "a timer run does not write a file whose declaration has uncommitted changes", live == "opus" and "uncommitted" in result["applied"]["generated"]["settings.json"])
    report = apply(pc)
    check("24 draft declaration", "a run from the terminal does write it", json.loads((pc.home / "settings.json").read_text())["model"] == "draft", str(report["generated"]))


def s25_broken_live_json():
    m = setup("s25")
    pc, mac = m["pc"], m["mac"]
    live = mac.home / "settings.json"
    live.write_text('{"model":', encoding="utf-8")
    declare(pc, {"model": "updated"})
    manual_commit(pc, "feat: update settings")
    git(pc.repo, "push", "-q", "origin", "main")
    sync(mac)
    check("25 broken live JSON", "a half-written settings file is kept and the failure is recorded", live.read_text() == '{"model":' and mac.state["apply_failed"])
    live.write_text(json.dumps({"model": "opus", "env": {"TIMEOUT": "120000"}, "theme": "dark"}))
    again = sync(mac)
    check("25 broken live JSON", "once the file is valid again the next run writes the new content", again["applied"] is not None and json.loads(live.read_text())["model"] == "updated")


def s26_json_types():
    pc = setup("s26")["pc"]
    target = pc.home / "settings.json"
    declare(pc, {"value": 1})
    apply(pc)
    target.write_text('{"value": true}', encoding="utf-8")
    declare(pc, {"value": 2})
    apply(pc)
    check("26 JSON types", "true and 1 are different values: the app's true survives", json.loads(target.read_text())["value"] is True)


SCENARIOS += [s18_copied_commit_held, s19_ownership_changes_upstream, s20_staged_version_kept, s21_fresh_deletion_waits, s22_path_collision,
              s23_push_keeps_failing, s24_draft_declaration, s25_broken_live_json, s26_json_types]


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
    pc.write(MODULE, "export const half = module(", age=0)
    declare(mac, {"model": "updated", "env": {"TIMEOUT": "120000"}, "theme": "dark"})
    manual_commit(mac, "feat: model")
    git(mac.repo, "push", "-q", "origin", "main")
    result = sync(pc)
    live = lambda: json.loads((pc.home / "settings.json").read_text())["model"]
    check("28 draft config", "while a config file is half edited, a timer run renders nothing", live() == "opus" and MODULE in result["applied"]["generated"]["settings.json"])
    (pc.repo / MODULE).unlink()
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


# ---- TypeScript, which each machine runs itself ------------------------------------------


def s31_local_build():
    machines = setup("s31")
    pc, mac, dev = machines["pc"], machines["mac"], machines["devbox"]
    (dev.home / "BUILD_FAILS").write_text("")
    pc.write(".gitignore", ".rig/\n")
    pc.write(SOURCE, "profile line 1\n\n\n\nprofile line 5\n")
    pc.write(MODULE, "module v1\n")
    manual_commit(pc, "feat: rig.ts")
    git(pc.repo, "push", "-q", "origin", "main")
    for machine in (pc, mac):
        sync(machine)
    check("31 local build", "each machine runs rig.ts itself and applies", mac.state.get("applied_head") == mac.head() and not mac.state.get("apply_pending"))

    pc.write(SOURCE, "profile line 1 from pc\n\n\n\nprofile line 5\n")
    manual_commit(pc, "feat: rig.ts on pc")
    git(pc.repo, "push", "-q", "origin", "main")
    mac.write(MODULE, "module v2 from mac\n")
    manual_commit(mac, "feat: module on mac")
    result = sync(mac)
    check("31 local build", "config edits on two machines merge with plain git", result["state"] == "ok" and "from pc" in mac.read(SOURCE) and "from mac" in mac.read(MODULE), result["why"])
    check("31 local build", "the merged sources are built and applied", result["applied"] is not None and mac.state.get("applied_head") == mac.head() and not mac.state.get("apply_pending"))
    git(mac.repo, "push", "-q", "origin", "main")
    result = sync(pc)
    check("31 local build", "the other machine takes the merge and applies it", result["applied"] is not None and pc.state.get("applied_head") == pc.head())

    result = sync(dev)
    check("31 local build", "a rig.ts that does not build applies nothing, and sync records a config that is not valid", result["state"] == "error" and result["why"].startswith("config-invalid") and result["applied"] is None and dev.state.get("apply_failed"))
    again = sync(dev)
    check("31 local build", "every sync runs rig.ts again", again["state"] == "error" and again["why"].startswith("config-invalid"))
    (dev.home / "BUILD_FAILS").unlink()
    result = sync(dev)
    check("31 local build", "once rig.ts builds, the next sync applies", result["applied"] is not None and not dev.state.get("apply_failed"))

    mac.write(MODULE, "module v3 half edited\n")
    pc.write(SOURCE, "profile line 1 from pc again\n\n\n\nprofile line 5\n")
    manual_commit(pc, "feat: rig.ts on pc again")
    git(pc.repo, "push", "-q", "origin", "main")
    result = sync(mac)
    check("31 local build", "an uncommitted edit of a file rig.ts loads holds the run back", result["applied"] is not None and mac.state.get("apply_pending"))


SCENARIOS += [s31_local_build]


# ---- m.when: calls that hold only on a machine where a condition does ------------------------

SIGNING_CONFIG = "[gpg]\n  format = ssh\n"
SIGNING = {"signing": ["GIT_SIGNING_FORMAT", "ssh", SIGNING_CONFIG]}
# The names .env.schema lets a machine leave unset.
OPTIONAL = "optional-values"


def signing_world(name: str, optional: bool = True) -> tuple[Machine, Machine]:
    """pc declares a file that holds where GIT_SIGNING_FORMAT is ssh, and pushes it."""
    m = setup(name)
    pc, mac = m["pc"], m["mac"]
    declare(pc, when=SIGNING)
    pc.write(OPTIONAL, "GIT_SIGNING_FORMAT\n" if optional else "")
    manual_commit(pc, "feat: ssh signing")
    git(pc.repo, "push", "-q", "origin", "main")
    return pc, mac


def s32_when_holds():
    _, mac = signing_world("s32")
    set_value(mac, "GIT_SIGNING_FORMAT", "ssh")
    result = sync(mac)
    signing = mac.home / "signing"
    check("32 when holds", "a file whose condition holds here is written", signing.exists() and signing.read_text() == SIGNING_CONFIG and result["applied"]["generated"].get("signing") == "written")


def s33_when_does_not_hold():
    _, mac = signing_world("s33")
    set_value(mac, "GIT_SIGNING_FORMAT", "gpg")
    result = sync(mac)
    generated = result["applied"]["generated"]
    check("33 when does not hold", "a file whose condition does not hold here is skipped, and nothing fails", not (mac.home / "signing").exists() and generated.get("signing", "").startswith("skipped") and not mac.state["apply_failed"], str(generated))
    again = sync(mac)
    check("33 when does not hold", "a skipped file makes no later run apply again", again["applied"] is None)


def s34_when_undecided():
    _, mac = signing_world("s34", optional=False)
    result = sync(mac)
    check("34 when undecided", "a condition whose value this machine lacks waits for it", not (mac.home / "signing").exists() and result["applied"]["generated"].get("signing") == "waits for GIT_SIGNING_FORMAT" and not mac.state["apply_failed"])
    set_value(mac, "GIT_SIGNING_FORMAT", "ssh")
    again = sync(mac)
    check("34 when undecided", "once the value is there, the next run writes the file although nothing new arrived", again["applied"] is not None and (mac.home / "signing").exists())


def s35_when_optional_unset():
    _, mac = signing_world("s35")
    result = sync(mac)
    generated = result["applied"]["generated"]
    check("35 when optional unset", "a condition on an optional value left unset does not hold, and nothing waits", not (mac.home / "signing").exists() and generated.get("signing", "").startswith("skipped") and not result["applied"]["waiting"], str(generated))
    again = sync(mac)
    check("35 when optional unset", "an unset optional value makes no later run apply again", again["applied"] is None)


def s36_when_after_step():
    m = setup("s36")
    pc, mac = m["pc"], m["mac"]
    declare(pc, when=SIGNING, steps={"GIT_SIGNING_FORMAT": "ssh"})
    pc.write(OPTIONAL, "")
    manual_commit(pc, "feat: a step writes how this machine signs")
    git(pc.repo, "push", "-q", "origin", "main")
    result = sync(mac)
    signing = mac.home / "signing"
    check("36 when after step", "a condition whose value a step writes waits on the run that writes it", not signing.exists() and result["applied"]["generated"].get("signing") == "waits for GIT_SIGNING_FORMAT")
    again = sync(mac)
    check("36 when after step", "the next run reads the value the step wrote and holds", signing.exists() and again["applied"]["generated"].get("signing") == "written" and not again["applied"]["waiting"])


SCENARIOS += [s32_when_holds, s33_when_does_not_hold, s34_when_undecided, s35_when_optional_unset, s36_when_after_step]


# ---- files written key by key: the profile owns the leaves it sets, the app keeps the rest ------


def declare_tool(pc: Machine, tool: dict) -> None:
    declare(pc, more={"tool.json": tool})
    manual_commit(pc, "feat: tool settings")
    git(pc.repo, "push", "-q", "origin", "main")


def s40_first_apply_keeps_app_keys():
    m = setup("s40")
    pc, mac = m["pc"], m["mac"]
    tool = mac.home / "tool.json"
    tool.write_text(json.dumps({"app": {"window": 3}, "telemetry": False}), encoding="utf-8")
    declare_tool(pc, {"telemetry": False, "editor": {"tab": 2}})
    sync(mac)
    check("40 first apply", "the first apply on a file that exists adds the profile's keys and touches nothing else", json.loads(tool.read_text()) == {"app": {"window": 3}, "telemetry": False, "editor": {"tab": 2}})
    before = tool.read_text()
    again = apply(mac)
    check("40 first apply", "a second apply changes nothing", tool.read_text() == before and "tool.json" not in again["generated"])


def s41_leaf_in_the_way():
    m = setup("s41")
    pc, mac = m["pc"], m["mac"]
    tool = mac.home / "tool.json"
    tool.write_text(json.dumps({"app": 1, "model": "sonnet"}), encoding="utf-8")
    declare_tool(pc, {"model": "opus", "added": 1})
    result = sync(mac)
    check("41 leaf in the way", "a leaf the file holds with another value is kept and reported, the others are written", json.loads(tool.read_text()) == {"app": 1, "model": "sonnet", "added": 1} and "model (own)" in result["applied"]["generated"].get("tool.json", ""))
    before = tool.read_text()
    again = apply(mac)
    check("41 leaf in the way", "a second apply changes nothing and still reports the kept leaf", tool.read_text() == before and again["generated"].get("tool.json") == "kept model (own)")


def s42_app_changes_owned_leaf():
    m = setup("s42")
    pc, dev = m["pc"], m["devbox"]
    settings = dev.home / "settings.json"
    data = json.loads(settings.read_text())
    data["env"]["TIMEOUT"] = "1"
    data["app"] = "mine"
    settings.write_text(json.dumps(data), encoding="utf-8")
    declare(pc, {**SETTINGS, "theme": "dim"})
    manual_commit(pc, "feat: dim theme")
    git(pc.repo, "push", "-q", "origin", "main")
    result = sync(dev)
    after = json.loads(settings.read_text())
    check("42 app changes owned leaf", "the app's change to a leaf aqt-rig wrote is kept and reported, the profile's change arrives", after["env"]["TIMEOUT"] == "1" and after["theme"] == "dim" and "env.TIMEOUT (app)" in result["applied"]["generated"].get("settings.json", ""))
    check("42 app changes owned leaf", "the app's own key is never touched", after["app"] == "mine")


def s43_removed_line():
    m = setup("s43")
    pc, mac = m["pc"], m["mac"]
    edited = {**SETTINGS, "theme": "light"}
    (mac.home / "settings.json").write_text(json.dumps(edited), encoding="utf-8")
    declare(pc, {"model": "opus", "env": {"TIMEOUT": "120000"}})
    manual_commit(pc, "feat: no theme")
    git(pc.repo, "push", "-q", "origin", "main")
    sync(pc)
    check("43 removed line", "a leaf the profile no longer sets is given back while it is as aqt-rig wrote it: removed, since nothing was there", "theme" not in json.loads((pc.home / "settings.json").read_text()))
    result = sync(mac)
    check("43 removed line", "one the app changed since is kept and reported, and is the app's from then on", json.loads((mac.home / "settings.json").read_text())["theme"] == "light" and "theme (since)" in result["applied"]["generated"].get("settings.json", "") and "theme" not in str(mac.state.get("records", {})))


def s44_overwrite():
    pc = setup("s44")["pc"]
    settings = pc.home / "settings.json"
    settings.write_text(json.dumps({**SETTINGS, "model": "sonnet", "theme": "light", "app": "mine"}), encoding="utf-8")
    declare(pc, {"model": "opus", "env": {"TIMEOUT": "120000"}})
    apply(pc)
    check("44 overwrite", "without --overwrite the app's values stay", json.loads(settings.read_text())["model"] == "sonnet")
    apply(pc, overwrite=("settings.json",))
    check("44 overwrite", "--overwrite takes the profile's value for every leaf it sets and touches no other key; a leaf the app changed after its line went is the app's", json.loads(settings.read_text()) == {"model": "opus", "env": {"TIMEOUT": "120000"}, "theme": "light", "app": "mine"})


def s45_overwrite_keeps_what_is_in_the_way():
    pc = setup("s45")["pc"]
    settings = pc.home / "settings.json"
    settings.write_text(json.dumps({**SETTINGS, "theme": {"appPreference": 1}}), encoding="utf-8")
    result = apply(pc, overwrite=("settings.json",))
    check("45 overwrite keeps what is in the way", "--overwrite never removes a leaf at another path: the app's object where the profile sets a leaf stays and is reported", json.loads(settings.read_text())["theme"] == {"appPreference": 1} and "theme (way)" in result["generated"].get("settings.json", ""))


def s46_deleted_file():
    pc = setup("s46")["pc"]
    settings = pc.home / "settings.json"
    settings.unlink()
    result = apply(pc)
    check("46 deleted file", "a file aqt-rig wrote key by key that the owner deleted is created again from what the profile wants", json.loads(settings.read_text()) == SETTINGS and result["generated"].get("settings.json") == "written")


def s47_sync_gives_back():
    m = setup("s47")
    pc, mac = m["pc"], m["mac"]
    tool = mac.home / "tool.json"
    tool.write_text(json.dumps({"app": 1, "cache": "~/mine"}), encoding="utf-8")
    declare_tool(pc, {"cache": "~/new", "added": 1})
    sync(mac)
    check("47 sync gives back", "an unattended sync writes what nothing holds and keeps a value in the way", json.loads(tool.read_text()) == {"app": 1, "cache": "~/mine", "added": 1})
    declare(pc)
    manual_commit(pc, "feat: no tool settings")
    git(pc.repo, "push", "-q", "origin", "main")
    result = sync(mac)
    check("47 sync gives back", "after a pull removed the lines, an unattended sync gives back: the key it added goes, the app's keys stay", json.loads(tool.read_text()) == {"app": 1, "cache": "~/mine"} and result["state"] == "ok")
    check("47 sync gives back", "and no record is left", "tool.json" not in mac.state.get("records", {}))


def s48_profile_switch():
    pc = setup("s48")["pc"]
    work = pc.home / "work.json"
    work.write_text(json.dumps({"app": True}), encoding="utf-8")
    pc.write(DECLARED, json.dumps({**json.loads((pc.repo / DECLARED).read_text()), "profiles": {"work": {"work.json": {"proxy": "http://proxy"}}}}))
    (pc.home / "PROFILE").write_text("work")
    apply(pc)
    check("48 profile switch", "the work profile writes its key beside the app's", json.loads(work.read_text()) == {"app": True, "proxy": "http://proxy"})
    (pc.home / "PROFILE").write_text("home")
    apply(pc)
    check("48 profile switch", "a machine that takes another profile gives back what only the old one declared", json.loads(work.read_text()) == {"app": True} and "work.json" not in pc.state.get("records", {}))


def s49_created_file_goes():
    m = setup("s49")
    pc, mac = m["pc"], m["mac"]
    tool, other = mac.home / "tool.json", mac.home / "other.json"
    other.write_text(json.dumps({"app": 1}), encoding="utf-8")
    declare(pc, more={"tool.json": {"added": 1}, "other.json": {"added": 1}})
    manual_commit(pc, "feat: tool settings")
    git(pc.repo, "push", "-q", "origin", "main")
    sync(mac)
    check("49 created file goes", "a file written key by key that did not exist is created", json.loads(tool.read_text()) == {"added": 1})
    declare(pc)
    manual_commit(pc, "feat: no tool settings")
    git(pc.repo, "push", "-q", "origin", "main")
    result = sync(mac)
    check("49 created file goes", "a file aqt-rig created goes when every key it wrote is given back and nothing else is in it", not tool.exists() and result["applied"]["generated"].get("tool.json") == "removed")
    check("49 created file goes", "a file that existed before stays with what it held", json.loads(other.read_text()) == {"app": 1})


def s50_target_changes_kind():
    pc = setup("s50")["pc"]
    tool = pc.home / "tool.json"
    pc.write("tool", "tool\n")
    declare(pc, more={"tool.json": {"added": 1}})
    apply(pc)
    check("50 target changes kind", "a file aqt-rig creates is there", json.loads(tool.read_text()) == {"added": 1})
    declare(pc, links={"tool.json": ["", "", "tool"]})
    apply(pc)
    check("50 target changes kind", "a file the profile declares as a link now is given back before the link is made, and leaves no record", tool.is_symlink() and "tool.json" not in pc.state.get("records", {}))


SCENARIOS += [s40_first_apply_keeps_app_keys, s41_leaf_in_the_way, s42_app_changes_owned_leaf, s43_removed_line, s44_overwrite, s45_overwrite_keeps_what_is_in_the_way, s46_deleted_file, s47_sync_gives_back, s48_profile_switch, s49_created_file_goes, s50_target_changes_kind]

# ---- files that travel both ways: a link marked sync: true ------

TOOL_DOC = {"editor": {"tab": 2}, "theme": "dark"}


def twoway_world(name: str) -> dict[str, Machine]:
    """pc declares ~/zshrc as a link marked sync: true, and every machine has synced it."""
    m = setup(name)
    pc = m["pc"]
    declare(pc, links={"zshrc": ["", "", "zshrc"]}, synced=["zshrc"])
    manual_commit(pc, "feat: files that travel")
    git(pc.repo, "push", "-q", "origin", "main")
    for machine in m.values():
        sync(machine)
    return m


def s51_marked_link_travels():
    m = twoway_world("s51")
    pc, mac = m["pc"], m["mac"]
    pc.write("zshrc", "alias v2 from pc\n")
    result = sync(pc)
    check("51 marked link travels", "a change to a marked link's source is committed after the quiet period and pushed", "zshrc" in result["committed"] and result["pushed"], result["why"])
    sync(mac)
    check("51 marked link travels", "and reaches the other machine through its link", (mac.home / "zshrc").read_text() == "alias v2 from pc\n")


def s52_marked_link_quiet():
    m = twoway_world("s52")
    pc = m["pc"]
    pc.write("zshrc", "alias half typed\n")
    stamp = time.time()
    os.utime(pc.repo / "zshrc", (stamp, stamp))
    result = sync(pc)
    check("52 marked link quiet", "a marked file changed within the quiet period is not committed", "zshrc" not in result["committed"] and "zshrc" in result["waiting"] and not result["pushed"])


def s60_one_mark_per_path():
    m = setup("s60")
    pc = m["pc"]
    pc.write("git/tool.json", json.dumps(TOOL_DOC, indent=1))
    pc.write("git/ignore", "*.log\n")
    declare(pc, links={"gitdir": ["", "", "git"], "tool.json": ["", "", "git/tool.json"]}, synced=["git", "git/tool.json"])
    manual_commit(pc, "feat: a marked folder around a marked file")
    git(pc.repo, "push", "-q", "origin", "main")
    sync(pc)
    pc.write("git/ignore", "*.log\n*.tmp\n")
    result = sync(pc)
    check("60 one mark per path", "a repo path under two marks is under neither, so sync commits nothing of it", "git" not in result["committed"] and "git/ignore" in result["waiting"] and not result["pushed"], json.dumps(result["committed"]))


SCENARIOS += [s51_marked_link_travels, s52_marked_link_quiet, s60_one_mark_per_path]


# ---- steps with an undo: what aqt-rig installed goes when its line goes ------------------------


def tool_world(name: str) -> dict[str, Machine]:
    m = setup(name)
    declare(m["pc"], tools=["tool"])
    manual_commit(m["pc"], "feat: install tool")
    git(m["pc"].repo, "push", "-q", "origin", "main")
    return m


def remove_tool(pc: Machine) -> None:
    declare(pc)
    manual_commit(pc, "feat: no tool")
    git(pc.repo, "push", "-q", "origin", "main")


def s61_step_undone():
    m = tool_world("s61")
    pc, mac = m["pc"], m["mac"]
    sync(pc)
    sync(mac)
    check("61 step undone", "a step with an undo installs on every machine", (pc.home / "tool").exists() and (mac.home / "tool").exists())
    remove_tool(pc)
    result = sync(mac)
    check("61 step undone", "a committed removal reaches the others through sync, where the undo waits for apply run by hand", (mac.home / "tool").exists() and result["applied"]["undo_waiting"] == ["tool"] and mac.state["installed"] == ["tool"])
    check("61 step undone", "a waiting undo does not make sync apply again", sync(mac)["applied"] is None)
    report = apply(mac)
    check("61 step undone", "apply run by hand undoes what aqt-rig installed there", not (mac.home / "tool").exists() and report["undone"] == ["tool"] and not mac.state["installed"])


def s62_step_found_in_place():
    m = tool_world("s62")
    pc, mac = m["pc"], m["mac"]
    (mac.home / "tool").write_text("the owner's\n")
    sync(pc)
    sync(mac)
    remove_tool(pc)
    result = sync(mac)
    check("62 step found in place", "a step whose check passed without aqt-rig running anything is never undone", (mac.home / "tool").read_text() == "the owner's\n" and result["applied"]["undone"] == [])


def s63_undo_fails():
    m = tool_world("s63")
    pc, mac = m["pc"], m["mac"]
    sync(pc)
    sync(mac)
    (mac.home / "UNDO_FAILS").write_text("x")
    remove_tool(pc)
    sync(mac)
    first = apply(mac)
    check("63 undo fails", "a failed undo fails the run and keeps its record", (mac.home / "tool").exists() and first["failed"] == ["undo tool"] and mac.state["installed"] == ["tool"])
    (mac.home / "UNDO_FAILS").unlink()
    again = sync(mac)
    check("63 undo fails", "sync applies again since the last apply failed, and the undo still waits for apply run by hand", again["applied"] is not None and again["applied"]["undo_waiting"] == ["tool"] and (mac.home / "tool").exists())
    apply(mac)
    check("63 undo fails", "the next apply run by hand tries it again, though nothing new arrived", not (mac.home / "tool").exists() and not mac.state["installed"])


def s64_step_renamed():
    m = tool_world("s64")
    pc, mac = m["pc"], m["mac"]
    sync(pc)
    sync(mac)
    declare(pc, tools=["tool2=tool"])
    manual_commit(pc, "refactor: rename tool")
    git(pc.repo, "push", "-q", "origin", "main")
    result = sync(mac)
    check("64 step renamed", "a renamed step keeps the record of what it installed, and no undo waits", (mac.home / "tool").exists() and result["applied"]["undo_waiting"] == [] and mac.state["installed"] == ["tool2=tool"])
    report = apply(mac)
    check("64 step renamed", "apply run by hand undoes nothing for it", (mac.home / "tool").exists() and report["undone"] == [])


SCENARIOS += [s61_step_undone, s62_step_found_in_place, s63_undo_fails, s64_step_renamed]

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
