"""Answers the questions of the Blood program at a real terminal. The Go one words them in its own way.

python3 terminal.py <go> <blood>     It needs pywinpty on Windows."""
import os, re, signal, sys, threading, time
from stories import MISE, SYSTEM, WINDOWS, World, cfg, clone, local_tool, program, put, src
if WINDOWS: from winpty import PtyProcess
else: import pty, select

bad = 0


def ready(w, fresh, prompt):
    # "upgrading" precedes the spawn. Interrupt only once the grandchild exists.
    if prompt is None: return os.path.isfile(os.path.join(w.home, ".started"))
    return plain(fresh).rstrip().endswith(prompt)


def talk(w, args, answers):
    """Types each answer once the text before it stands at the end. Returns the exit code, the screen and what was never asked."""
    if not WINDOWS: return talk_unix(w, args, [(ask, key.replace("\x1a\r\n", "\x04").replace("\r\n", "\n")) for ask, key in answers])
    p = PtyProcess.spawn([w.program, *args, "--repo", w.repo, "--no-color"], cwd=w.root, env=w.env(), dimensions=(50, 250))
    seen = []; todo = list(answers); began = time.time()

    def listen():
        try:
            while True: seen.append(p.read(4096))
        except (EOFError, OSError, ConnectionError): pass
    threading.Thread(target=listen, daemon=True).start()
    heard = 0
    while p.isalive() and time.time() - began < 60:
        time.sleep(0.2)
        if todo and ready(w, "".join(seen[heard:]), todo[0][0]):
            heard = len(seen); p.write(todo.pop(0)[1])
    if p.isalive(): p.terminate(force=True); return None, plain("".join(seen)), todo
    time.sleep(0.5)
    return p.exitstatus, w.clean(plain("".join(seen))), todo


def talk_unix(w, args, answers):
    pid, screen = pty.fork()
    if pid == 0:
        os.chdir(w.root); os.execve(w.program, [w.program, *args, "--repo", w.repo, "--no-color"], {**w.env(), "TERM": "dumb"})
    seen = fresh = ""; todo = list(answers); began = time.time()
    while time.time() - began < 60:
        if select.select([screen], [], [], 0.2)[0]:
            try: said = os.read(screen, 4096)
            except OSError: break
            if not said: break
            text = said.decode("utf-8", "replace")
            seen += text
            fresh += text
        if todo and ready(w, fresh, todo[0][0]):
            fresh = ""
            os.write(screen, todo.pop(0)[1].encode())
    late = time.time() - began >= 60
    if late: os.kill(pid, signal.SIGKILL)
    code = os.waitstatus_to_exitcode(os.waitpid(pid, 0)[1]); os.close(screen)
    return None if late else code, w.clean(plain(seen)), todo


def plain(text): return re.sub(r"\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\x1b\[[0-9;?]*[A-Za-z]|\x1b[=>]", "", text)


def stopped(code): return code is not None and code > 0


def text(w, path):
    try: return open(os.path.join(w.root, path), encoding="utf-8").read()
    except OSError: return None


def check(what, name, moves, args, answers, holds):
    global bad
    w = World("blood", "terminal-" + name)
    for move in moves: move(w)
    code, screen, left = talk(w, args, answers)
    held = bool(holds(w, code, screen, left)); bad += not held
    print("ok   " if held else "WRONG", what, flush=True)
    if not held: print(f"--- exit {code}, not asked: {left}\n{screen}", flush=True)


MACHINE = "home/.config/aqt-rig/machine.yaml"
two = src("rig.ts", 'import { profile, rig } from "aqt-rig"\nexport default rig({ profiles: { a: profile("%s", (m) => { m.text("~/.a", "1") }), b: profile("%s", (m) => { m.text("~/.b", "1") }) }, default: {} })\n' % (SYSTEM, SYSTEM))
init = ["init", "--no-timer"]
check("init asks for a profile until one is named", "pick", [two], init, [("[a]:", "c\r\n"), ("[a]:", "b\r\n")],
      lambda w, code, screen, left: code == 0 and not left and text(w, "home/.b") == "1" and "profile: b" in text(w, MACHINE))
for key, name in (("\x03", "Ctrl-C"), ("\x1a\r\n", "end of input")):
    check(f"{name} at that question saves nothing", "leave", [two], init, [("[a]:", key)], lambda w, code, screen, left: stopped(code) and not left and text(w, MACHINE) is None)
way = [src("a/b", "hi"), cfg('m.link("~/.d", "a"); m.text("~/.c", "x")'), put(".d", "mine"), put(".c", "mine")]
check("a no keeps what is in the way", "way", way, ["apply"], [("[y/N]", "n\r\n")], lambda w, code, screen, left: code == 0 and not left and text(w, "home/.d") == "mine" and text(w, "home/.c") == "mine")
check("a yes moves it aside", "way", way, ["apply"], [("[y/N]", "yes\r\n")], lambda w, code, screen, left: code == 0 and not left and text(w, "home/.d/b") == "hi" and text(w, "home/.c") == "x")
check("Ctrl-C keeps it too", "way", way, ["apply"], [("[y/N]", "\x03")], lambda w, code, screen, left: stopped(code) and not left and text(w, "home/.d") == "mine")
if not WINDOWS:
    interactive = [cfg('m.step("prompt", { check: exists("~/.done"), run: shell`printf ask: >/dev/tty; read answer </dev/tty; printf %s "$answer" > ~/.done` })')]
    check("a step can read from the terminal", "interactive", interactive, ["apply"], [("ask:", "ok\r\n")], lambda w, code, screen, left: code == 0 and not left and text(w, "home/.done") == "ok")
values = [src(".env.schema", "# The address in commits\n# @required @sensitive=false\nMAIL=\n# @required @sensitive\nTOKEN=\n"), src(".gitignore", ".env.local\n.rig/\n"),
          cfg('m.text("~/.a", env.MAIL)\nm.text("~/.t", env.TOKEN)'), clone]
check("init downloads after a yes, asks for values and shows no secret", "values", values, init, [("[y/N]:", "y\r\n"), ("MAIL:", "me@x é\r\n"), ("TOKEN:", "s3cret-word\r\n")],
      lambda w, code, screen, left: code == 0 and not left and "The address in commits" in screen and "s3cret" not in screen and text(w, "home/.a") == "me@x é" and text(w, "home/.t") == "s3cret-word")
late = 'start "" /b cmd /c "echo started>%USERPROFILE%\\.started & ping -n 6 127.0.0.1 >nul & echo late>%USERPROFILE%\\.late"'
SLOW_SH = """#!/bin/sh
[ "$1" = upgrade ] || { echo '{"node": [{"version":"1","installed":true,"active":true}]}'; exit; }
(touch "$HOME/.started"; sleep 6; touch "$HOME/.late") & sleep 30; touch "$HOME/.up"
"""
def slow(w):
    program(w, "mise", MISE.replace("(echo progress 1>&2", "(echo progress 1>&2 & " + late + " & ping -n 30 127.0.0.1 >nul"), SLOW_SH)
    local_tool(w, "mise")


check("Ctrl-C in an upgrade ends it and what it started", "upgrade", [src("rig.yaml", "upgrade:\n  every: daily\n  managers: [mise]\n"), slow], ["upgrade"], [(None, "\x03")],
      lambda w, code, screen, left: stopped(code) and not left and not time.sleep(8) and not any(os.path.exists(os.path.join(w.home, name)) for name in (".up", ".late")))
sys.exit(bad > 0)
