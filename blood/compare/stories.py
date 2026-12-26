"""Runs stories with the Go and the Blood program on twin homes and compares what is left.

A story is a list of moves. A move changes the repo or the home, or runs a command. After every
command the output, the exit code, the home, the repo, the records and the history must be the same.

python3 stories.py <go> <blood> [names...]     go-0.10.0 lies beside <go>. It needs Python 3.12."""
import hashlib, json, os, re, shutil, stat, subprocess, sys, tempfile, time
from concurrent.futures import ThreadPoolExecutor

WINDOWS = sys.platform == "win32"
SYSTEM = "windows" if WINDOWS else "mac" if sys.platform == "darwin" else "linux"
EXE = ".exe" if WINDOWS else ""
if WINDOWS: import _winapi, msvcrt
else: import fcntl

GO, BLOOD = (os.path.abspath(p) for p in sys.argv[1:3])
# The short name of a temporary folder of Windows, such as RUNNER~1, is another spelling of each path in it.
HOMES = tempfile.TemporaryDirectory(prefix="rig-", dir=os.path.realpath(tempfile.gettempdir()))
ROOT = HOMES.name
GIT = os.path.dirname(shutil.which("git"))

# Stands in for the real scheduler, which only real.sh and real.ps1 may reach.
SCHEDULER = {"windows": ("schtasks", """@echo off
echo %*>>"%USERPROFILE%\\.scheduler.log"
if exist "%USERPROFILE%\\.scheduler.broken" (echo no service 1>&2 & exit /b 5)
if "%1"=="/Create" (echo on>"%USERPROFILE%\\.scheduler.on" & exit /b 0)
if "%1"=="/Delete" (del "%USERPROFILE%\\.scheduler.on" & exit /b 0)
if exist "%USERPROFILE%\\.scheduler.on" (exit /b 0)
exit /b 1
"""), "mac": ("launchctl", """#!/bin/sh
echo "$@" >> "$HOME/.scheduler.log"
[ -e "$HOME/.scheduler.broken" ] && { echo "no service" >&2; exit 5; }
case "$1" in
bootstrap) touch "$HOME/.scheduler.on" ;;
bootout) rm -f "$HOME/.scheduler.on" ;;
print) [ -e "$HOME/.scheduler.on" ] || { echo "Could not find service" >&2; exit 113; } ;;
esac
"""), "linux": ("systemctl", """#!/bin/sh
echo "$@" >> "$HOME/.scheduler.log"
[ -e "$HOME/.scheduler.broken" ] && { echo "no bus" >&2; exit 1; }
case "$2" in
enable) touch "$HOME/.scheduler.on" ;;
disable) rm -f "$HOME/.scheduler.on" ;;
is-active) [ -e "$HOME/.scheduler.on" ] || exit 3 ;;
show) echo "ExecStart=" ;;
esac
""")}[SYSTEM]


def write(path, text, mode=None):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    if os.path.islink(path): os.unlink(path)
    with open(path, "wb") as f: f.write(text if isinstance(text, bytes) else text.encode())
    if mode and not WINDOWS: os.chmod(path, mode)


def program(w, name, windows, unix):
    """A program of this name for a world, as a batch file or a shell script."""
    path = os.path.join(w.root, "bin", name)
    write(path + ".cmd", windows.replace("\n", "\r\n")) if WINDOWS else write(path, unix, 0o755)


def local_tool(w, name):
    """Put a fixture tool in the world's installer folder, ahead of host tools."""
    if SYSTEM == "mac" and os.access("/opt/homebrew/bin/" + name, os.X_OK):
        raise RuntimeError(f"Homebrew's {name} would run before the fixture")
    source = os.path.join(w.root, "bin", name + (".cmd" if WINDOWS else ""))
    target_folder = os.path.join(w.home, ".local", "bin")
    os.makedirs(target_folder, exist_ok=True)
    target = os.path.join(target_folder, os.path.basename(source))
    shutil.copy(source, target)
    if not WINDOWS: os.chmod(target, 0o755)


def copy(path, to):
    os.makedirs(os.path.dirname(to), exist_ok=True)
    # A program that Python writes cannot start while another thread forks.
    shutil.copy(path, to) if WINDOWS else subprocess.run(["cp", path, to], check=True)


def rig(body, name="main"):
    return ('import { profile, rig, local, enforce, sync, env, fmt, shell, exists, script, unchanged } from "aqt-rig"\n'
            'export default rig({ profiles: { %s: profile("%s", (m) => {\n%s\n}) }, default: { %s: "%s" } })\n' % (name, SYSTEM, body, SYSTEM, name))


def is_link(path): return os.path.islink(path) or os.path.isjunction(path)


def drop(path):
    """Removes a tree without following a link in it. git keeps its objects read-only."""
    def again(remove, p, _): os.chmod(p, stat.S_IWRITE); remove(p)
    if os.path.isjunction(path): os.rmdir(path)
    elif os.path.islink(path): os.unlink(path)
    elif os.path.isdir(path): shutil.rmtree(path, onexc=again)
    elif os.path.exists(path): os.unlink(path)


class World:
    def __init__(self, who, name):
        self.who = who; self.program = GO if who == "go" else BLOOD
        self.root = os.path.join(ROOT, name, who); self.git = False
        drop(self.root)
        self.home = os.path.join(self.root, "home"); self.repo = os.path.join(self.root, "repo")
        os.makedirs(self.home); os.makedirs(self.repo)
        program(self, SCHEDULER[0], SCHEDULER[1], SCHEDULER[1])
        write(os.path.join(self.repo, "rig.yaml"), ""); write(os.path.join(self.repo, "rig.ts"), rig(""))

    def env(self):
        settings = {"HOME": self.home, "GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1"}
        if not WINDOWS: return {**settings, "PATH": os.path.join(self.root, "bin") + ":/usr/bin:/bin", "USER": "dev", "LANG": "C.UTF-8"}
        system = os.environ["SystemRoot"]
        path = ";".join([os.path.join(self.root, "bin"), GIT, os.path.join(system, "System32"), system])
        kept = {k: os.environ[k] for k in ("SystemRoot", "SystemDrive", "ComSpec", "TEMP", "TMP", "PATHEXT", "NUMBER_OF_PROCESSORS", "ProgramFiles", "ProgramData") if k in os.environ}
        return {**settings, **kept, "PATH": path, "USERPROFILE": self.home, "LOCALAPPDATA": os.path.join(self.home, "AppData", "Local"), "USERNAME": "dev"}

    def run(self, args): return self.bare([*args, "--repo", self.repo])

    def shared(self, args):
        """Works on the repo as a share of the network."""
        return self.bare([*args, "--repo", "\\\\localhost\\" + self.repo.replace(":", "$", 1)])

    def bare(self, args):
        r = subprocess.run([self.program, *(a.replace("ROOT", self.root).replace("\\", os.sep) for a in args)], env=self.env(), cwd=self.root, capture_output=True, stdin=subprocess.DEVNULL, timeout=600)
        return r.returncode, self.clean(r.stdout.decode("utf-8", "replace")), self.clean(r.stderr.decode("utf-8", "replace"))

    def editor(self):
        """Opens the project as TypeScript does, and stays a moment before it ends the conversation."""
        def framed(n, method, **params):
            body = json.dumps({"jsonrpc": "2.0", "id": n, "method": method, "params": params}).encode()
            return b"Content-Length: %d\r\n\r\n%s" % (len(body), body)
        p = subprocess.Popen([self.program, "__map-rig-data"], env=self.env(), cwd=self.root, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        p.stdin.write(framed(1, "initialize") + framed(2, "openProject", projectHandle="h", configFileName=self.repo.replace("\\", "/") + "/tsconfig.json"))
        p.stdin.flush(); time.sleep(3)
        p.stdin.write(framed(3, "closeProject", projectHandle="h")); p.stdin.flush()
        out, err = p.communicate(timeout=60)
        return p.returncode, self.clean(re.sub(r"Content-Length: \d+\r\n\r\n", "\n", out.decode())), self.clean(err.decode())

    def push(self):
        """Pushes with git, so that the hook runs the program of this side."""
        copy(self.program, os.path.join(self.root, "bin", "aqt-rig" + EXE))
        r = subprocess.run(["git", "push", "-q", "origin", "main"], cwd=self.repo, env=self.env(), capture_output=True, timeout=120)
        return r.returncode, self.clean(r.stdout.decode()), self.clean(r.stderr.decode())

    def clean(self, text):
        for path, name in ((self.root, "ROOT"), (self.program, "PROGRAM"), (os.path.join(self.root, "bin", "aqt-rig" + EXE), "PROGRAM")):
            for spelled in (path.replace("\\", "\\\\"), path, path.replace("\\", "/"), "/" + path[0].lower() + path[2:].replace("\\", "/"),
                            path.replace(":", "$", 1).replace("\\", "\\\\"), path.replace(":", "$", 1)) if WINDOWS else (path,): text = text.replace(spelled, name)
        text = re.sub(r"\d{4}-\d\d-\d\dT[\d:.]+(Z|[+-]\d\d:\d\d)", "TIME", text)
        text = re.sub(r'"duration_ms": \d+', '"duration_ms": 0', text)
        text = re.sub(r'"configIdentity":"[0-9a-f]{64}"', '"configIdentity":"HASH"', text)
        text = re.sub(r"\b([0-9a-f]{40}|[0-9a-f]{7,12})\b(?!/)", "HASH", text)
        for said, same in WORDS: text = re.sub(said, same, text)
        return text

    def tree(self):
        found = {}
        for top in ("home", "repo", "fresh", "two"):
            for folder, folders, files in os.walk(os.path.join(self.root, top)):
                for name in list(folders) + files:
                    path = os.path.join(folder, name); rel = os.path.relpath(path, self.root).replace("\\", "/")
                    if "/aqt-rig/tools/node/" in rel and rel.endswith(("/bin/npm", "/bin/npx")): continue
                    if is_link(path):
                        found[rel] = ("junction" if os.path.isjunction(path) else "link", self.clean(os.readlink(path).removeprefix("\\\\?\\")))
                        if name in folders: folders.remove(name)
                    elif rel.endswith(".lock") or "/.rig" in rel or "/.git/" in rel + "/": continue
                    elif os.path.isdir(path): found[rel] = ("folder", self.mode(path))
                    else: found[rel] = ("file", self.mode(path), self.content(path, rel))
        return found

    def mode(self, path):
        """Not of a folder for settings, which Blood makes more private, or of a tool, which has the modes of its archive there."""
        rel = os.path.relpath(path, self.root)
        if WINDOWS or "/aqt-rig/tools/" in rel or rel in ("home/.config", "home/.config/aqt-rig"): return ""
        return oct(stat.S_IMODE(os.lstat(path).st_mode))

    def content(self, path, rel):
        data = open(path, "rb").read()
        if "/aqt-rig/tools/" in rel: return hashlib.sha256(data).hexdigest()
        if "/timer/" in rel and rel.endswith(".xml"): return self.clean(data.decode("utf-16"))
        if "/records/" in rel or rel.endswith("state.json"): return plain(json.loads(self.clean(data.decode())))
        return self.clean(data.decode("utf-8", "surrogateescape"))


def plain(value, key=""):
    """A record without what the two programs may write in another way."""
    if isinstance(value, dict):
        value = {k: plain(v, k) for k, v in value.items() if not (k == "tree" and "folder" in value or k == "declared" and "address" in value or k == "duration_ms")}
        if value.get("address", 0) is None: value["address"] = []
        return value
    if isinstance(value, list):
        value = [plain(v) for v in value]
        return sorted(value, key=lambda v: json.dumps(v, sort_keys=True)) if key == "records" else value
    return value


# What the Blood program says in its own words, also on Linux.
WORDS = [(r"(answered \d+)[ \w]*", r"\1"), (r"git rev-parse [^:]*: ", "git rev-parse: "),
         # Git and curl phrase the same unavailable-network failures differently across
         # versions and operating systems. Keep the comparison about the operation, not
         # the host's diagnostic wording.
         (r"fatal: not a git repository[^\"\n]*", "fatal: not a git repository"),
         (r"Get \\?\"https://[^\"\\]+\\?\": dial tcp: lookup[^\"\n]*", "network failure"),
         (r"curl: \(6\) Could not resolve host: [^\"\n]*", "network failure"),
         (r"could not ask whether aqt-rig ([^ ]+) has a release, so nothing is pinned: (?:download: )?network failure", r"aqt-rig \1 has no release, so nothing is pinned: download: network failure"),
         (r"could not ask whether aqt-rig ([^ ]+) has a release, so nothing is installed: (?:download: )?network failure", r"aqt-rig \1 has no release, so nothing is installed: download: network failure"),
         (r"download https://[^\"\n]*: network failure", "download: network failure"),
         (r"\(or any of the parent directories\)[^'\"\n]*", "(..)"),
         (r"(parse json: |invalid character )[^\n\"]*(\"[^\n\"]*\" after offset \d+)?", "BAD JSON"),
         (r"rename \S+ (\S+): Access is denied\.", r"\1: Permission denied"), (r"; did you mean [^?\n]*\?", ""), (r": executable file not found in [$%]PATH%?", ""),
         (r"(rig\.ts:\d+):\d+", r"\1"), (r"TypeError: [^\n\"]*? at rig", "TypeError at rig")]


def compare(name, step, worlds, ran):
    problems = []
    def say(what, go, blood):
        if go != blood: problems.append(f"--- {name} step {step}: {what}\n  go:    {go!r}\n  blood: {blood!r}")
    say("exit", ran[0][0], ran[1][0])
    for i, stream in ((1, "stdout"), (2, "stderr")):
        a, b = (r[i].splitlines() for r in ran)
        for k in range(max(len(a), len(b))): say(f"{stream} line {k + 1}", a[k] if k < len(a) else None, b[k] if k < len(b) else None)
    a, b = (w.tree() for w in worlds)
    for path in sorted(set(a) | set(b)): say(path, a.get(path), b.get(path))
    if worlds[0].git:
        for where in ("repo", "remote.git"):
            for ask in (["log", "--topo-order", "--format=%s|%an|%b"], ["ls-tree", "-r", "HEAD"]): say(f"git {ask[0]} in {where}", *(g(os.path.join(w.root, where), *ask) for w in worlds))
    return problems


def story(name):
    moves = STORIES[name]
    worlds = [World(who, name) for who in ("go", "blood")]
    for step, move in enumerate(moves, 1):
        if move == "apply": move = ("run", "apply")
        if not isinstance(move, tuple):
            for w in worlds: move(w)
            continue
        ran = [getattr(w, move[0])(*([list(move[1:])] if move[1:] else [])) for w in worlds]
        problems = compare(name, step, worlds, ran)
        if problems: return problems
    return []


# The moves.
def cfg(body): return lambda w: write(os.path.join(w.repo, "rig.ts"), rig(body))
def put(path, text, mode=None): return lambda w: write(os.path.join(w.home, path), text, mode)
def src(path, text, mode=None): return lambda w: write(os.path.join(w.repo, path), text, mode)
def rm(path): return lambda w: drop(os.path.join(w.home, path))
def over(target): return ("run", "apply", "--overwrite", target)


def ln(path, to):
    """A junction for a folder, as every other tool on Windows makes one, and a symbolic link otherwise."""
    def move(w):
        at = os.path.join(w.home, path); target = os.path.normpath(to.replace("REPO", w.repo).replace("HOME", w.home))
        os.makedirs(os.path.dirname(at), exist_ok=True); drop(at)
        _winapi.CreateJunction(target, at) if WINDOWS and os.path.isdir(target) else os.symlink(target, at)
    return move


def g(folder, *args):
    who = {f"GIT_{role}_{what}": value for role in ("AUTHOR", "COMMITTER") for what, value in (("NAME", "me"), ("EMAIL", "me@example.test"))}
    env = {**os.environ, **who, "GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1"}
    return subprocess.run(["git", *args], cwd=folder, env=env, check=True, capture_output=True, text=True).stdout


def old(w):
    then = time.time() - 7200
    for folder, folders, files in os.walk(w.repo, topdown=False):
        if ".git" in folder.split(os.sep): continue
        for name in files: os.utime(os.path.join(folder, name), (then, then))
        os.utime(folder, (then, then))


def clone(w):
    """Makes the repo a clone with a remote, and `other`, the clone of another machine."""
    g(w.root, "init", "-q", "--bare", "-b", "main", "remote.git"); g(w.repo, "init", "-q", "-b", "main")
    for key, value in (("user.name", "me"), ("user.email", "me@example.test")): g(w.repo, "config", key, value)
    g(w.repo, "add", "-A"); g(w.repo, "commit", "-qm", "first"); g(w.repo, "remote", "add", "origin", os.path.join(w.root, "remote.git"))
    g(w.repo, "push", "-qu", "origin", "main"); g(w.root, "clone", "-q", "remote.git", "other"); w.git = True


def has(path, text):
    """What the home must hold here, so that two programs that fail alike do not pass."""
    def move(w):
        at = os.path.join(w.home, path); found = open(at, encoding="utf-8").read() if os.path.isfile(at) else None
        if found != text: raise AssertionError(f"{w.who}: {path} holds {found!r} and not {text!r}")
    return move


def link_text(path, text):
    """A symbolic link that holds just this text."""
    def move(w):
        at = os.path.join(w.home, path)
        os.makedirs(os.path.dirname(at), exist_ok=True); drop(at)
        os.symlink(text.replace("/", os.sep), at)
    return move


def leads_to(link, path):
    """The link is still one, and it leads to a private file at `path`, or to none."""
    def move(w):
        at = os.path.join(w.home, link)
        if not os.path.islink(at): raise AssertionError(f"{w.who}: {link} is no link any more")
        if path is None:
            if os.path.isfile(at): raise AssertionError(f"{w.who}: {link} leads to a file")
        elif os.path.realpath(at) != os.path.realpath(os.path.join(w.home, path)) or not WINDOWS and stat.S_IMODE(os.stat(at).st_mode) != 0o600:
            raise AssertionError(f"{w.who}: {link} leads to {os.path.realpath(at)}")
    return move


def works(*args):
    """Runs a command whose words the two programs may choose. The next command compares what it left."""
    def move(w):
        code, out, err = w.bare(list(args))
        if code: raise AssertionError(f"{w.who}: {args} ended with {code}\n{out}{err}")
    return move


def repo_at(path):
    """A repo of the owner in the home, with a file that no commit has."""
    def move(w):
        at = os.path.join(w.home, path)
        write(os.path.join(at, "rig.yaml"), ""); write(os.path.join(at, "rig.ts"), rig(""))
        g(at, "init", "-q", "-b", "main"); g(at, "add", "-A"); g(at, "commit", "-qm", "first")
        write(os.path.join(at, "mine.ts"), "mine")
    return move


def older(module):
    """Lists the copy of a module as one that an older release made, with a file that is gone since."""
    def move(w):
        folder = os.path.join(w.repo, "lib", module); files = {}
        write(os.path.join(folder, "gone.ts"), "export const gone = 1;\n")
        for at, _, names in os.walk(folder):
            for name in names: files[os.path.relpath(os.path.join(at, name), folder).replace("\\", "/")] = open(os.path.join(at, name), "rb").read().replace(b"\r\n", b"\n")
        listed = os.path.join(w.repo, "lib", "modules.json"); copies = json.load(open(listed))
        for copy in copies["modules"]:
            if copy["name"] == module: copy.update(version="1.0.0", hash=hashlib.sha256(b"".join(b"%s\0%d\0%s" % (name.encode(), len(files[name]), files[name]) for name in sorted(files))).hexdigest())
        write(listed, json.dumps(copies, indent=2) + "\n")
    return move


def move_in(what, path, to):
    """Copies or renames a folder of the repo, as a run that was cut off leaves it."""
    return lambda w: {"copy": shutil.copytree, "rename": os.rename}[what](os.path.join(w.repo, path), os.path.join(w.repo, to))


def lib_is(*names):
    """What the folder of copies holds, so that two programs that fail alike do not pass."""
    def move(w):
        found = sorted(os.listdir(os.path.join(w.repo, "lib")))
        if found != sorted(names): raise AssertionError(f"{w.who}: lib holds {found}")
    return move


def swap(w):
    """The other program goes on with this home."""
    w.program = BLOOD if w.program == GO else GO


def commit(message="mine"): return lambda w: (g(w.repo, "add", "-A"), g(w.repo, "commit", "-qm", message))
def push(w): g(w.repo, "push", "-q", "origin", "main")


def substitute_tree(w):
    """Git calls the checkout clean, but the committed tree never declared the new configuration."""
    original = g(w.repo, "rev-parse", "HEAD^{tree}").strip()
    g(w.repo, "add", "rig.ts")
    shown = g(w.repo, "write-tree").strip()
    g(w.repo, "replace", original, shown)


def original_tree(w):
    g(w.repo, "replace", "-d", g(w.repo, "replace", "-l").strip())
    g(w.repo, "restore", "--source=HEAD", "--staged", "--worktree", "--", "rig.ts")


def other(path, text, message="theirs"):
    def move(w):
        o = os.path.join(w.root, "other"); g(o, "pull", "-q", "--rebase"); write(os.path.join(o, path), text)
        g(o, "add", "-A"); g(o, "commit", "-qm", message); g(o, "push", "-q")
    return move


MISE = """@echo off
if "%1"=="ls" goto ls
if "%1"=="outdated" (echo {"node": {"current": "1", "latest": "2"}} & exit /b 0)
if "%1"=="upgrade" (echo progress 1>&2 & echo on>"%USERPROFILE%\\.up")
exit /b 0
:ls
if exist "%USERPROFILE%\\.up" (echo {"node": [{"version":"2","installed":true,"active":true}]}) else (echo {"node": [{"version":"1","installed":true,"active":true}]})
"""


MISE_SH = """#!/bin/sh
case "$1" in
ls) v=1; [ -e "$HOME/.up" ] && v=2; echo '{"node": [{"version":"'$v'","installed":true,"active":true}]}' ;;
outdated) echo '{"node": {"current": "1", "latest": "2"}}' ;;
upgrade) echo progress >&2; touch "$HOME/.up" ;;
esac
"""


def mise(w):
    program(w, "mise", MISE, MISE_SH)
    local_tool(w, "mise")


def unavailable_mise(w):
    # Even a dry run can find the machine's package manager outside PATH.
    program(w, "mise", "@exit /b 127\n", "#!/bin/sh\nexit 127\n")
    local_tool(w, "mise")


def held_open(path):
    """Keeps a file open the way most programs of Windows do, so nobody may replace it."""
    return lambda w: setattr(w, "held", open(os.path.join(w.home, path), "rb"))


def let_go(w): w.held.close()


def locked(w):
    """Holds the lock of a run as the Go program does, on Windows on the first byte of the file."""
    path = os.path.join(w.home, ".local", "state", "aqt-rig", "sync.lock"); os.makedirs(os.path.dirname(path), exist_ok=True)
    w.held = open(path, "a+b"); w.held.seek(0)
    msvcrt.locking(w.held.fileno(), msvcrt.LK_NBLCK, 1) if WINDOWS else fcntl.flock(w.held, fcntl.LOCK_EX | fcntl.LOCK_NB)


def meets_go(w):
    """A step that starts the Go program on the same home while this one runs."""
    copy(GO, os.path.join(w.root, "bin", "go-rig" + EXE))
    write(os.path.join(w.repo, "rig.ts"), rig('m.step("s", { check: exists("~/.said"), run: shell`go-rig apply --repo . > ~/.said 2>&1; echo $? >> ~/.said` })'))


RIGS = r"""@echo off
if "%1"=="ls" goto ls
if "%1"=="install" (mkdir "ROOT\rigs\0.10.0" & copy "ROOT\bin\next.exe" "ROOT\rigs\0.10.0\aqt-rig.exe" >nul)
exit /b 0
:ls
if exist "ROOT\rigs\0.10.0" (type "ROOT\both.json") else (type "ROOT\one.json")
"""


RIGS_SH = """#!/bin/sh
case "$1" in
ls) if [ -e ROOT/rigs/0.10.0 ]; then cat ROOT/both.json; else cat ROOT/one.json; fi ;;
install) mkdir ROOT/rigs/0.10.0 && cp ROOT/bin/next ROOT/rigs/0.10.0/aqt-rig ;;
esac
"""


def from_mise(w):
    """Runs the program of this side from where a stand-in for mise says it installed it. The next release is the Go one."""
    at = os.path.join(w.root, "rigs", "dev", "aqt-rig" + EXE); copy(w.program, at); w.program = at
    copy(os.path.join(os.path.dirname(GO), "go-0.10.0" + EXE), os.path.join(w.root, "bin", "next" + EXE))
    listed = lambda active, *all: json.dumps([{"version": v, "install_path": os.path.join(w.root, "rigs", v), "installed": True, "active": v == active} for v in all])
    write(os.path.join(w.root, "one.json"), listed("dev", "dev")); write(os.path.join(w.root, "both.json"), listed("0.10.0", "dev", "0.10.0"))
    program(w, "mise", RIGS.replace("ROOT", w.root), RIGS_SH.replace("ROOT", w.root))
    local_tool(w, "mise")


def repo_link(w):
    """A link to the repo: a junction on Windows, but not for the Go program, which follows none."""
    at = os.path.join(w.root, "link")
    _winapi.CreateJunction(w.repo, at) if WINDOWS and w.who == "blood" else os.symlink(w.repo, at, target_is_directory=True)


def git_shim(w):
    """Leaves only a git.cmd on the PATH for the Blood program. The Go one reads no result of git through it."""
    if w.who == "blood": write(os.path.join(w.root, "bin", "git.cmd"), '@"%s" %%*\r\n' % shutil.which("git"))


dry = ("run", "apply", "--dry-run"); dj = ("run", "apply", "--dry-run", "--json"); aj = ("run", "apply", "--json")
sy = ("run", "sync"); sj = ("run", "sync", "--json"); sd = ("run", "sync", "--dry-run")
st = ("run", "status"); sjs = ("run", "status", "--json")
add = ("run", "module", "add", "argus"); update = ("run", "module", "update", "argus")
SK = 'm.skills("~/.claude/skills", "s")'

STORIES = {
    "text": [cfg('m.text("~/.a", "x\\n")'),dry,"apply","apply",put(".a","edit"),"apply",cfg('m.text("~/.a", "y\\n")'),"apply",over("~/.a"),"apply",cfg(""),dry,"apply","apply"],
    "text-mine": [put(".a","mine\n",0o640),cfg('m.text("~/.a", "x\\n")'),dry,"apply",over("~/.a"),"apply",cfg(""),"apply"],
    "text-same": [put(".a","x\r\n"),cfg('m.text("~/.a", "x\\n")'),"apply",cfg('m.text("~/.a", "y\\n")'),"apply",cfg(""),"apply"],
    "json": [put(".c/s.json",'{\n  "mine": 1,\n  "a": 2\n}\n'),cfg('m.json("~/.c/s.json", { a: 1, b: { c: [1, 2], d: "é<&>" } })'),dry,dj,"apply",over("~/.c/s.json"),aj,put(".c/s.json",'{"mine":1,"a":5,"b":{"c":[1],"d":"é<&>"},"new":1.50}'),dry,"apply",cfg('m.json("~/.c/s.json", { b: { c: [1, 2, 3] } })'),"apply",cfg(""),dry,"apply"],
    "json-local": [cfg('m.json("~/.x.json", { a: local(1), l: [1] })'),"apply",put(".x.json",'{"a": 2, "l": []}'),"apply",cfg('m.json("~/.x.json", { a: local(3), l: [1] })'),dj,"apply",over("~/.x.json")],
    "json-shape": [put(".x.json",'{"a": {"b": 1}, "c": 3}'),cfg('m.json("~/.x.json", { a: 1, c: { d: 1 } })'),dry,"apply",over("~/.x.json")],
    "json-broken": [put(".x.json",'{"a": '),cfg('m.json("~/.x.json", { a: 1 })'),dry],
    "toml": [put(".t.toml",'# top\na = 1 # one\n[t]\nb = "x"\n\n[u]\nc = 1\n'),cfg('m.toml("~/.t.toml", { a: 2, t: { b: "y", n: 1.5 }, v: { w: true } })'),dry,"apply",over("~/.t.toml"),"apply",cfg('m.toml("~/.t.toml", { a: 2 })'),"apply",cfg(""),"apply"],
    "toml-new": [cfg('m.toml("~/.t.toml", { a: 2, t: { b: "y" } })'),"apply",cfg('m.toml("~/.t.toml", { t: { b: "y" } })'),"apply",cfg(""),"apply"],
    "ini": [cfg('m.ini("~/.npmrc", { a: 1, "x": " sp", s: { k: "a;b", t: true } })'),"apply",cfg('m.ini("~/.npmrc", { a: 2 })'),"apply",cfg(""),"apply"],
    "git": [cfg('m.gitconfig("~/.gitconfig", { user: { name: "A \\"B\\"", email: "a@b" }, "url": { "git@x:": { insteadOf: ["a", "b"] } }, core: { editor: "vi # x" } })'),"apply",put(".gitconfig","[user]\n\tname = me\n"),"apply",cfg(""),"apply"],
    "when": [cfg('m.when(m.arch.is("nope"), () => m.text("~/.a", "x")); m.when(m.arch.is("x64"), () => m.text("~/.b", "x"))'),dry,"apply",cfg('m.when(m.arch.is("nope"), () => m.text("~/.b", "x"))'),dj,"apply"],
    "fact": [cfg('m.text("~/.a", fmt`h=${m.home} u=${m.user} a=${m.arch}\\n`); m.json("~/.b.json", { h: m.home, w: m.wsl })'),"apply"],
    "link": [src("a/b","hi"),cfg('m.link("~/.b", "a/b"); m.link("~/.d", "a"); m.link("~/.no", "gone")'),dry,dj,"apply","apply",cfg('m.link("~/.b", "a/b")'),dry,"apply",cfg(""),"apply"],
    "link-gone": [src("a/b","hi"),src("a/c","hi"),cfg('m.link("~/.b", "a/b")'),"apply",cfg('m.link("~/.b", "a/c")'),"apply",ln(".b","HOME/elsewhere"),dry,"apply",cfg(""),"apply"],
    "link-clean": [src("a/b","hi"),ln(".k/x","REPO/a/zz"),ln(".k/y","HOME/nowhere"),cfg('m.clean("~/.k")'),dry,"apply"],
    "link-to-file": [src("a/b","hi"),cfg('m.link("~/.b", "a/b")'),"apply",cfg('m.text("~/.b", "new")'),dry,"apply",cfg('m.link("~/.b", "a/b")'),dry,"apply"],
    "format": [cfg('m.text("~/.b", "{}")'),"apply",cfg('m.json("~/.b", { a: 1 })'),dry,"apply",cfg('m.text("~/.b", "z")'),"apply"],
    "behind": [src("d/x","1"),ln(".d","REPO/d"),cfg('m.text("~/.d/y", "z"); m.link("~/.d/q", "d/x")'),dry,"apply"],
    "link-file": [src("d/x",'{"a": 1}'),ln(".x","REPO/d/x"),cfg('m.json("~/.x", { b: 1 })'),dry,"apply",cfg(""),"apply"],
    "other-link": [put("real",'{"a": 1}'),ln(".x","HOME/real"),cfg('m.json("~/.x", { b: 1 })'),dry,dj,"apply"],
    "folder-way": [put(".x/f","1"),cfg('m.json("~/.x", { b: 1 })'),dry,"apply"],
    "skills": [src("s/one/SKILL.md","x"),src("s/g/two/SKILL.md","x"),src("s/three/SKILL.md","x"),cfg('m.skills("~/.claude/skills", "s", { exclude: ["three"] }); m.skills("~/.agents/skills", "s", { only: ["g/*"], requires: { two: "no-such-command" } })'),dry,"apply","apply",put(".claude/skills/three","mine"),cfg('m.skills("~/.claude/skills", "s")'),dry,dj,"apply",cfg(""),dry,"apply"],
    "skills-link": [src("s/one/SKILL.md","x"),put("else/x","1"),ln(".claude/skills","HOME/else"),cfg('m.skills("~/.claude/skills", "s")'),dry,"apply"],
    "mixed-kind": [src("a/b","hi"),put(".b","mine"),cfg('m.link("~/.b", "a/b"); m.text("~/.n/e/w", "1")'),"apply",cfg('m.text("~/.b", "x")'),"apply",over("~/.b"),cfg(""),"apply"],
    "overwrite-unknown": [cfg('m.text("~/.a", "x")'),over("~/.zz"),over("~/../.a")],
    "pinned": [src("rig.yaml",'rig: "0.6.1"\n'),cfg('m.text("~/.a", "x")'),dry,"apply"],
    "bom": [put(".x.json",'\ufeff{"a": 1}\r\n'),cfg('m.json("~/.x.json", { b: 1 })'),"apply"],
    "big-numbers": [put(".x.json",'{"n": 12345678901234567890123, "f": 1.0, "e": 1E5}'),cfg('m.json("~/.x.json", { n: 1, z: 1 })'),over("~/.x.json"),cfg(""),"apply"],
    "deleted": [cfg('m.json("~/.x.json", { a: 1 }); m.text("~/.a", "x")'),"apply",rm(".x.json"),rm(".a"),dry,"apply"],
    "step": [cfg('m.step("one", { check: exists("~/.one"), run: shell`echo hi; echo err >&2; touch ~/.one`, undo: shell`rm ~/.one` })'),dry,"apply","apply",cfg(""),dry,"apply","apply"],
    "step-fail": [cfg('m.step("bad", { check: exists("~/.no"), run: shell`echo some output; exit 7` }); m.step("two", { check: shell`test -e ~/.two`, run: shell`touch ~/.two` }); m.step("half", { check: exists("~/.half"), run: shell`true` })'),dry,dj,"apply",aj],
    "step-env": [cfg('m.step("e", { env: { HOMEDIR: m.home, WHO: fmt`x-${m.arch}` }, check: exists("~/.e"), run: shell`echo "$HOMEDIR $WHO $PWD" > ~/.e` })'),dry,"apply"],
    "step-undo-fails": [cfg('m.step("u", { check: exists("~/.u"), run: shell`touch ~/.u`, undo: shell`exit 3` })'),"apply",cfg(""),"apply",rm(".u"),"apply","apply"],
    "step-script": [src("bin/go.sh","#!/bin/sh\necho $0 >> ~/.log\n",0o755),src("data/x","1"),cfg('m.step("s", { check: unchanged("data"), run: script("bin/go.sh") })'),dry,"apply","apply",src("data/x","2"),dry,"apply",src("data/y","2",0o755),"apply",cfg(""),"apply"],
    "values": [src(".env.schema","# @type=string\nNAME=\n"),cfg('m.text("~/.a", fmt`n=${env.NAME}\\n`); m.text("~/.b", "x"); m.step("e", { env: { N: env.NAME }, check: exists("~/.e"), run: shell`touch ~/.e` })'),dry,dj,"apply",("run","apply","--require-values"),("run","diff"),("run","why","~/.a")],
    "sync": [src("s/one/SKILL.md","x"),cfg(SK+'; m.text("~/.a", "1")'),clone,old,sd,sy,sy,src("s/one/SKILL.md","y"),sy,old,sd,sj,src("s/two/SKILL.md","2"),old,sy,other("s/three/SKILL.md","3"),sd,sy,sj],
    "own-skills": [src("s/one/SKILL.md","x"),cfg(SK+'; m.text("~/.a", "1")'),clone,"apply",src("s/one/SKILL.md","y"),src("s/two/SKILL.md","y"),dry,"apply",cfg(SK+'; m.text("~/.a", "2")'),commit("all"),src("s/one/SKILL.md","z"),sy,cfg(SK+'; m.text("~/.a", "3")'),lambda w: g(w.repo,"commit","-qm","c","rig.ts"),sy],
    "sync-config": [src("s/one/SKILL.md","x"),cfg(SK),clone,cfg(SK+'; m.text("~/.a", "1")'),old,sy,commit("config"),old,sy,sy,push,sy,other("rig.ts",rig('m.text("~/.a", "2")')),sy,sj],
    "sync-conflict": [src("s/one/SKILL.md","x"),cfg(SK),clone,other("s/one/SKILL.md","theirs"),src("s/one/SKILL.md","mine"),old,sd,sy,sj,sy],
    "sync-merge": [src("s/one/SKILL.md","x"),cfg(SK),clone,other("s/two/SKILL.md","theirs"),src("s/three/SKILL.md","mine"),old,sd,sy,sy],
    "sync-held": [cfg('m.text("~/.a", "1")'),clone,sy,cfg('m.text("~/.a", "2")'),sy,src("rig.ts","nope()\n"),sy,sj,commit("broken"),sy],
    "sync-no-push": [src("s/one/SKILL.md","x"),cfg(SK),clone,src("s/one/SKILL.md","y"),old,("run","sync","--no-push"),("run","sync","--no-push","--json"),sy],
    "sync-local": [src("s/one/SKILL.md","x"),cfg(SK),lambda w: (g(w.repo,"init","-q","-b","main"),g(w.repo,"config","user.name","me"),g(w.repo,"config","user.email","me@x"),g(w.repo,"add","-A"),g(w.repo,"commit","-qm","first")),src("s/one/SKILL.md","y"),old,sd],
    "sync-none": [sy,sj],
    "sync-shared": [cfg('m.json("~/.s.json", { theme: sync("dark", ["dark", "light"]) })'),clone,sy,put(".s.json",'{"theme": "light"}'),sy,sj,sy,put(".s.json",'{"theme": "pink"}'),sy,sj],
    "hook": [cfg('m.text("~/.a", "1")'),clone,"apply",cfg('m.text("~/.a", "2")'),commit("ok"),("push",),cfg('m.nope()'),commit("bad"),("push",)],
    "status": [src("s/one/SKILL.md","x"),src("a/b","hi"),cfg(SK+'; m.text("~/.a", "1"); m.link("~/.b", "a/b"); m.text("~/.v", fmt`${env.X}`)'),st,sjs,put(".a","mine"),"apply",st,sjs,("run","timer","on"),st,sjs,rm(".claude/skills/one"),put(".claude/skills/one/x","mine"),st,sjs,cfg("m.nope()"),st,sjs,src("rig.yaml","sync: 3\n"),st,sjs],
    "status-git": [src("s/one/SKILL.md","x"),cfg(SK+'; m.text("~/.a", "1")'),clone,st,sjs,sy,st,sjs,src("s/one/SKILL.md","y"),src("s/two/SKILL.md","y"),src("else","1"),st,sjs,old,st,sjs,commit("both"),st,sjs,other("s/three/SKILL.md","3"),lambda w: g(w.repo,"fetch","-q"),st,sjs,src("s/one/SKILL.md","z"),lambda w: g(w.repo,"add","-A"),st,sjs],
    "status-stopped": [src("s/one/SKILL.md","x"),cfg(SK),clone,other("s/one/SKILL.md","theirs"),src("s/one/SKILL.md","mine"),old,sy,st,sjs],
    "timer": [("run","timer","off"),("run","timer","on"),("run","timer","on","--json"),("run","timer","off"),("run","timer","off","--json"),src("rig.yaml","sync:\n  every: 90m\nupgrade:\n  every: daily\n  managers: [mise]\n"),("run","timer","on"),put(".scheduler.broken",""),("run","timer","on"),("run","timer","off"),("run","timer","off","--json")],
    "diff-why": [src("a/b","hi"),src("s/one/SKILL.md","x"),put(".t.txt","one\ntwo\nthree\n"),put(".s.json",'{"mine": 1, "a": 2}'),cfg('m.text("~/.t.txt", "one\\n2\\nthree\\n"); m.json("~/.s.json", { a: 1, b: { c: 2 } }); m.link("~/.b", "a/b"); m.skills("~/.claude/skills", "s"); m.text("~/.new", "n\\n")'),
  ("run","diff"),("run","diff","~/.t.txt"),("run","diff","--json"),("run","diff","~/.nope"),("run","why","~/.t.txt"),("run","why","~/.b"),("run","why","~/.nope"),("run","why","~/.s.json","--json"),"apply",
  ("run","diff"),("run","why","~/.t.txt"),("run","why","~/.s.json"),("run","why","~/.b"),("run","why","~/.claude/skills/one"),over("~/.t.txt"),put(".new","edited\n"),("run","diff"),("run","diff","~/.new"),("run","why","~/.new"),cfg(""),("run","diff"),("run","why","~/.new")],
    "diff-edges": [put(".a","no newline"),put(".b",""),put(".c","x\r\ny\r\n"),cfg('m.text("~/.a", "no newline\\n"); m.text("~/.b", "z\\n"); m.text("~/.c", "x\\ny\\n")'),("run","diff"),("run","diff","--json"),"apply",("run","diff")],
    "bytes": [put(".a",b"\xff\xfe\x00"),cfg('m.text("~/.a", "x")'),"apply",over("~/.a"),cfg(""),"apply"],
    "json-new": [cfg('m.json("~/.x/y.json", { a: 1, b: { c: 2 } })'),"apply","apply",cfg('m.json("~/.x/y.json", { a: 1 })'),"apply",cfg(""),"apply"],
    "json-room": [cfg('m.json("~/.x.json", { a: { b: 1 } })'),"apply",cfg('m.json("~/.x.json", { a: 1 })'),dry,"apply",cfg('m.json("~/.x.json", { a: { c: 1 } })'),"apply"],
    "link-way": [src("a/b","hi"),put(".b","mine"),put(".d/x","mine"),ln(".o","HOME/elsewhere"),cfg('m.link("~/.b", "a/b"); m.link("~/.d", "a"); m.link("~/.o", "a")'),dry,"apply",("run","apply","--json")],
    "profile-own": [lambda w: write(os.path.join(w.home, ".config/aqt-rig/machine.yaml"),f"repo: {w.repo}\nprofile: c\n"),cfg('m.text("~/.a", "x")'),dry,"apply",aj,lambda w: write(os.path.join(w.home, ".config/aqt-rig/machine.yaml"),f"repo: {w.repo}\n"),"apply"],
    "scheduled": [src("rig.yaml","upgrade:\n  every: daily\n  managers: [mise]\n"),cfg('m.text("~/.a", "1")'),mise,clone,sd,("run","sync","--scheduled"),("run","sync","--scheduled","--json"),sd,st],
    "status-old": [put(".local/state/aqt-rig/state.json",json.dumps({"sync":{"last":{"state":"push-failed","at":"2026-01-02T03:04:05Z","reason":{"code":"push-failed","message":"no"},"held":2,"shared_settings":[{"file":"~/.s","key":"a","state":"held","reason":"no-push"},{"file":"~/.s","key":"b","state":"conflict"}]},"first_attempt_at":"2026-01-01T00:00:00Z","push_failing_since":"2026-01-02T00:00:00Z"},"apply":{"started_at":"2026-01-02T03:04:05Z","at":"2026-01-02T03:04:05Z","unattended":True,"failed":["a","b","c","d","e","f","g"],"undo_waiting":["u"],"in_the_way":["/x"]},"upgrade":{"at":"2026-01-02T03:04:05Z","managers":[{"manager":"mise","outcome":"failed","message":"no"},{"manager":"brew","outcome":"skipped","message":"why","changed":[{"tool":"a","from":"1","to":"2"}]}]},"report":{"at":"2026-01-02T03:04:05Z","error":"down"},"extensions":{"commit":"abc","folder":"x","failed":[{"name":"n","event":"sync","error":"boom","at":"2026-01-02T03:04:05Z"},{"name":"m","event":"apply","error":"boom","at":"2026-01-02T03:04:05Z"}]}})),st,sjs],
    "status-pin": [src("rig.yaml",'rig: "0.6.1"\n'),st,sjs,src("rig.yaml",'rig: ">=9.0.0"\nupgrade:\n  managers: [mise]\n'),st,sjs],
    "step-undo-edit": [cfg('m.step("u", { check: exists("~/.u"), run: shell`touch ~/.u`, undo: shell`rm ~/.u` })'),"apply",cfg('m.step("u", { check: exists("~/.u"), run: shell`touch ~/.u`, undo: shell`rm ~/.u; touch ~/.gone` })'),dry,"apply",cfg('m.step("v", { check: exists("~/.u"), run: shell`touch ~/.u`, undo: shell`rm ~/.u; touch ~/.gone` })'),dry,"apply",cfg('m.when(m.arch.is("nope"), () => m.step("v", { check: exists("~/.u"), run: shell`touch ~/.u`, undo: shell`rm ~/.u; touch ~/.gone` }))'),dj,"apply"],
    "sync-broken": [src("s/one/SKILL.md","x"),cfg(SK),clone,sy,other("rig.ts","export default nope\n"),sy,sj,src("rig.ts","nope()\n"),sy],
    "sync-offline": [src("s/one/SKILL.md","x"),cfg(SK),clone,sy,lambda w: g(w.repo,"remote","set-url","origin","ssh://nowhere.invalid/x.git"),src("s/one/SKILL.md","y"),old,lambda w: setattr(w,"git",False),sy],
    "sync-replaced": [cfg('m.text("~/.a", "saved")'),clone,cfg('m.text("~/.a", "other")'),substitute_tree,sy,has(".a",None),original_tree,sy,has(".a","saved")],
    "sync-settings": [cfg('m.json("~/.s.json", { a: 1 })'),clone,sy,put(".s.json",'{"a": 5, "b": 1}'),sy,sj,sd],
    "values-none": [cfg('m.text("~/.a", fmt`n=${env.NAME}\\n`)'),dry,"apply"],
    "case": [cfg('m.text("~/.Conf/A", "x\\n")'), "apply", cfg('m.text("~/.conf/a", "y\\n")'), dry, "apply", cfg(""), "apply"],
    "crlf": [put(".x.json", '{\r\n  "a": 1\r\n}\r\n'), cfg('m.json("~/.x.json", { b: 1 })'), "apply", cfg(""), "apply"],
    "relink-folder": [src("a/x", "1"), src("b/x", "2"), cfg('m.link("~/.d", "a")'), "apply", cfg('m.link("~/.d", "b")'), dry, "apply", "apply", cfg(""), "apply"],
    "locked": [cfg('m.text("~/.a", "x")'), locked, "apply", aj, sy, let_go, "apply"],
    "link-named-alike": [src("a/b","hi"),src("other/b","hi"),src("c/b","hi"),ln("..d.aqt-rig-new","REPO/other"),cfg('m.link("~/.d", "a")'),"apply",cfg('m.link("~/.d", "c")'),"apply"],
    "handover": [src("a/b","hi"),src("c/b","hi"),put(".c","mine"),put(".s.json",'{"mine": 1, "a": 5}'),put(".t.toml","# mine\nz = 1\n"),
        cfg('m.text("~/.c", "x"); m.json("~/.s.json", { a: 1, b: [1] }); m.toml("~/.t.toml", { a: 1 }); m.gitconfig("~/.g", { user: { name: "a" } }); m.link("~/.l", "a"); m.step("s", { check: exists("~/.up"), run: shell`touch ~/.up`, undo: shell`rm ~/.up` })'),
        over("~/.c"),has(".c","x"),has(".l/b","hi"),has(".up",""),swap,dry,"apply",st,
        cfg('m.text("~/.c", "y"); m.json("~/.s.json", { a: 2 }); m.toml("~/.t.toml", { a: 2, b: 1 }); m.gitconfig("~/.g", { user: { name: "b" } }); m.link("~/.l", "c"); m.step("s", { check: exists("~/.up"), run: shell`touch ~/.up`, undo: shell`rm ~/.up` })'),
        dry,"apply",has(".c","y"),put(".s.json",'{"mine": 2, "a": 3}'),swap,dry,"apply",st,swap,cfg(""),dry,"apply",has(".c","mine"),has(".l/b",None),has(".up",None),swap,"apply",st],
    "handover-sync": [cfg('m.text("~/.c", "x")'),clone,("run","sync"),swap,other("a","1"),("run","sync"),st,src("b","2"),commit(),swap,("run","sync"),other("rig.ts",rig('m.text("~/.c", "y")')),swap,("run","sync"),has(".c","y"),swap,("run","sync"),st],
    "meets-go": [meets_go, "apply"],
    "linked-repo": [src("a/b", "hi"), cfg('m.link("~/.d", "a"); m.text("~/.a", "x")'), repo_link,
                    ("bare", "apply", "--repo", "ROOT\\link"), ("bare", "apply", "--repo", "ROOT\\link"), ("bare", "status", "--repo", "ROOT\\link"), "apply"],
    "long-link": [src("a/b", "hi"), cfg('m.link("~/%s/d", "a"); m.link("~/%s/f", "a/b")' % (("/".join(["n" * 60] * 5),) * 2)), "apply", "apply", cfg(""), "apply"],
    "init": [("run", "init", "--no-timer"), st, ("run", "init", "--no-timer", "--json")],
    "init-timer": [("run", "init"), st, ("run", "timer", "off"), st],
    "editor": [src("s/one/SKILL.md", "x"), src("tsconfig.json", '{"contentMappers": [{"package": "./.rig/mapper"}]}'), cfg(SK), ("run", "apply"), ("editor",)],
    "upgrade": [src("rig.yaml", "upgrade:\n  every: daily\n  managers: [mise]\n"), unavailable_mise, ("run", "upgrade", "--dry-run"), mise, ("run", "upgrade", "--dry-run"), ("run", "upgrade"), ("run", "upgrade", "--json"), st],
    "self-upgrade": [unavailable_mise, ("run", "self-upgrade", "0.10.0"), from_mise, ("run", "timer", "on"), ("run", "self-upgrade", "0.10.0", "--dry-run"), ("run", "self-upgrade", "0.10.0"), ("run", "self-upgrade", "0.10.0", "--json")],
    "new": [("bare", "new", "ROOT\\fresh"), ("bare", "validate", "--repo", "ROOT\\fresh"), ("bare", "module", "list", "--repo", "ROOT\\fresh"), ("bare", "module", "add", "git", "--repo", "ROOT\\fresh"), ("bare", "module", "outdated", "--repo", "ROOT\\fresh"), ("bare", "module", "update", "--repo", "ROOT\\fresh"), ("bare", "new", "ROOT\\fresh"), ("bare", "new", "ROOT\\two", "--values", "--upgrade", "mise", "--skill", "local", "--json")],
    # A dotfiles manager keeps the settings of a machine behind links, which may be there before the files.
    "settings-links": [move for name, flags in (("machine.yaml", ("--id", "new")), ("report.token", ("--report-token-file", "token"))) for move in [
        lambda w: (drop(os.path.join(w.home, ".config")), drop(os.path.join(w.home, "vault")), write(os.path.join(w.root, "token"), "s3cret\n")),
        link_text(".config/aqt-rig/" + name, "../../vault/" + name), ("run", "init", "--no-timer", *flags), leads_to(".config/aqt-rig/" + name, None),
        lambda w: os.mkdir(os.path.join(w.home, "vault")), ("run", "init", "--no-timer", *flags), leads_to(".config/aqt-rig/" + name, "vault/" + name), ("run", "init", "--no-timer", *flags),
        put("vault/" + name, "id: was\n", 0o644), ("run", "init", "--no-timer", *flags), leads_to(".config/aqt-rig/" + name, "vault/" + name),
        lambda w, name=name: (drop(os.path.join(w.home, "vault", name)), os.makedirs(os.path.join(w.home, "store"), exist_ok=True)),
        link_text("store/deep", "../vault"), link_text(".config/aqt-rig/" + name, "../../store/deep/../first/" + name), link_text("first/" + name, "../vault/" + name),
        # Windows takes a .. with the name before it, and every other system with what that link leads to.
        link_text("store/first/" + name, "../../vault/windows-" + name),
        ("run", "init", "--no-timer", *flags), leads_to(".config/aqt-rig/" + name, "vault/" + ("windows-" if WINDOWS else "") + name),
        link_text(".config/aqt-rig/" + name, "../../vault"), *([] if name == "machine.yaml" else [("run", "init", "--no-timer", *flags), leads_to(".config/aqt-rig/" + name, None)]),
        *([] if name == "machine.yaml" else [link_text(".config/aqt-rig/" + name, name), ("run", "init", "--no-timer", *flags), leads_to(".config/aqt-rig/" + name, None)])]],
    # What is beside a new folder, or where a copy waits for its place, can be the owner's.
    "init-beside": [repo_at(".x.aqt-rig-new"), works("init", "ROOT\\home\\.x.aqt-rig-new", "--repo", "ROOT\\home\\x", "--no-timer", "--install-tools", "never"), has(".x.aqt-rig-new/mine.ts", "mine"), has("x/rig.yaml", ""), has("x/mine.ts", None), ("bare", "status", "--repo", "ROOT\\home\\x")],
    "new-beside": [put(".n.aqt-rig-new/mine.ts", "mine"), ("bare", "new", "ROOT\\home\\n", "--yes", "--skill", "none"), has(".n.aqt-rig-new/mine.ts", "mine"), put("e/.aqt-rig-new/mine.ts", "mine"), ("bare", "new", "ROOT\\home\\e", "--yes", "--skill", "none"), has("e/.aqt-rig-new/mine.ts", "mine"),
        lambda w: os.mkdir(os.path.join(w.home, "empty")), ("bare", "new", "ROOT\\home\\empty", "--yes", "--skill", "none")],
    "skill-beside": [put(".claude/skills/.aqt-rig.aqt-rig-new/mine", "mine"), ("bare", "skill", "install", "--global"), has(".claude/skills/.aqt-rig.aqt-rig-new/mine", "mine")],
    "module-stage": [src("lib/.argus.aqt-rig-new/mine.ts", "mine"), add, lib_is(".argus.aqt-rig-new"), lambda w: drop(os.path.join(w.repo, "lib")), add, older("argus"), src("lib/.argus.aqt-rig-new/mine.ts", "mine"), update, add, lib_is(".argus.aqt-rig-new", "argus", "modules.json"),
        lambda w: drop(os.path.join(w.repo, "lib/.argus.aqt-rig-new")), src("lib/.argus.aqt-rig-new", "mine"), update, lambda w: drop(os.path.join(w.repo, "lib/.argus.aqt-rig-new")),
        src("lib/.argus.aqt-rig-new/.aqt-rig-tmp-x", "mine"), update, lambda w: drop(os.path.join(w.repo, "lib/.argus.aqt-rig-new")), update, lib_is("argus", "modules.json")],
    "module-old": [add, older("argus"), move_in("rename", "lib/argus", "lib/.argus.aqt-rig-old"), src("lib/argus/mine.ts", "mine"), update, add, lib_is(".argus.aqt-rig-old", "argus", "modules.json"),
        lambda w: drop(os.path.join(w.repo, "lib/argus")), src("lib/.argus.aqt-rig-old/more.ts", "mine"), move_in("copy", "lib/.argus.aqt-rig-old", "lib/argus"), update, lib_is(".argus.aqt-rig-old", "argus", "modules.json")],
    # What a run that was cut off left is ended, whichever program began it.
    "module-recovery": [add, older("argus"), move_in("rename", "lib/argus", "lib/.argus.aqt-rig-old"), update, lib_is("argus", "modules.json"), older("argus"), move_in("copy", "lib/argus", "lib/.argus.aqt-rig-old"), update, lib_is("argus", "modules.json"),
        older("argus"), move_in("copy", "lib/argus", "lib/.argus.aqt-rig-new"), update, lib_is("argus", "modules.json"), move_in("copy", "lib/argus", "lib/.argus.aqt-rig-new"), src("lib/.argus.aqt-rig-new/.aqt-rig-tmp-index.ts", "import"), src("lib/.argus.aqt-rig-new/.index.ts.ABCDEFGHIJKLMNOPQRSTUVWXYZ", ""), older("argus"), update, lib_is("argus", "modules.json")],
    "skill": [("bare", "skill", "install", "--global"), ("bare", "skill", "install", "--global"), put(".claude/skills/aqt-rig/sync.md", "old"), ("bare", "skill", "install", "--global")],
    "pin": [("run", "pin", "0.6.1", "--dry-run"), ("run", "pin", "0.6.1"), ("run", "pin", "99.0.0"), st],
    "env": [("run", "env", "add", "NPM_TOKEN"), ("run", "env", "add", "MAIL", "--public"), ("run", "env", "add", "NPM_TOKEN", "--json")],
    # Downloads Varlock, TypeScript and Node, and has them do their work.
    "tools": [src("tsconfig.json", '{"compilerOptions": {"module": "nodenext", "noEmit": true, "strict": true, "skipLibCheck": true}, "include": ["rig.ts", ".rig/*.ts"], "contentMappers": [{"package": "./.rig/mapper"}]}'),
              src(".env.schema", "# @required @sensitive=false\nMAIL=\n# @required @sensitive\nTOKEN=\n"), src(".gitignore", ".env.local\n.rig/\n"), src("extensions/a/index.ts", "console.log('EXTENSION', process.platform)\n"),
              cfg('m.text("~/.a", env.MAIL); m.text("~/.t", env.TOKEN); m.step("s", { env: { T: env.TOKEN }, check: exists("~/.s"), run: shell`printf %s "$T" > ~/.s` })'), clone,
              ("run", "tools"), ("run", "tools", "--install-tools", "auto"), ("run", "tools"), "apply", src(".env.local", "MAIL=me@x\nTOKEN=s3cret word\n"), dry, "apply",
              has(".a", "me@x"), has(".t", "s3cret word"), ("run", "validate"), ("run", "validate", "--json"), st,
              cfg('m.text("~/.a", env.MIAL)'), ("run", "validate"), src(".env.schema", "# @type=nonsense\nMAIL=\n"), ("run", "validate"), "apply"],
    "plan": [cfg('m.text("~/.a", "x"); m.link("~/.b", "rig.yaml")'), ("run", "plan", "main"), ("run", "plan", "main", "--json"), ("run", "profiles"), ("run", "validate"), ("run", "validate", "--json")],
    "errors": [cfg("m.nope()"), dry, ("run", "validate"), cfg('m.text("C:/x", "1")'), ("run", "validate"), cfg('m.text("~/a\\\\b", "1")'), ("run", "validate")],
}
# A file that is open can be replaced everywhere else, and only Windows has shares, batch files and PowerShell.
if WINDOWS: STORIES |= {
    "open-file": [cfg('m.text("~/.a", "x")'), "apply", held_open(".a"), cfg('m.text("~/.a", "y")'), "apply", let_go, "apply"],
    "git-shim": [src("s/one/SKILL.md", "x"), cfg(SK), clone, git_shim, src("s/one/SKILL.md", "y"), old, sy, st],
    "pwsh": [cfg('m.step("p", { check: exists("~/.p"), run: { pwsh: "Set-Content -Path $env:HOME/.p -Value hi" } })'), dry, "apply", "apply"],
    "share": [src("a/b", "hi"), src("f", "hi"), cfg('m.link("~/.d", "a"); m.link("~/.f", "f"); m.text("~/.a", "x")'), ("shared", "apply", "--dry-run"), ("shared", "apply"), ("shared", "status")],
}
if not SYSTEM == "linux": STORIES |= {
    "other-case": [src("rig.yaml", "sync:\n  every: 90m\n"), ("bare", "timer", "on", "--home", "ROOT\\HOME", "--repo", "ROOT\\REPO"), ("bare", "timer", "off", "--home", "ROOT\\HOME", "--repo", "ROOT\\REPO")],
}

if __name__ == "__main__":
    wanted = sys.argv[3:] or list(STORIES); bad = 0
    def attempt(name):
        try: return name, story(name)
        except Exception as e: return name, [f"--- {name}: {type(e).__name__} {e}"]
    with ThreadPoolExecutor(os.cpu_count()) as pool:
        for name, problems in pool.map(attempt, wanted):
            print("DIFF " if problems else "ok   ", name, flush=True)
            if problems: bad += 1; print("\n".join(problems[:12]), flush=True)
    print(f"{bad} of {len(wanted)} stories differ")
    sys.exit(bad > 0)
