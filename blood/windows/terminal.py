"""Answers the questions of aqt-rig at a real Windows console, with the Go and the Blood program.

python terminal.py <go.exe> <blood.exe>     It needs pywinpty."""
import os, re, sys, threading, time
from winpty import PtyProcess
from stories import MISE, World, cfg, clone, put, src, write

bad = 0


def talk(w, args, answers):
    """Types each answer once the text before it stands at the end. Returns the exit code, the screen and what was never asked."""
    p = PtyProcess.spawn([w.program, *args, "--repo", w.repo, "--no-color"], cwd=w.root, env=w.env(), dimensions=(50, 250))
    seen = []; todo = list(answers); began = time.time()

    def listen():
        try:
            while True: seen.append(p.read(4096))
        except (EOFError, OSError, ConnectionError): pass
    threading.Thread(target=listen, daemon=True).start()
    heard = 0
    while p.isalive() and time.time() - began < 120:
        time.sleep(0.2)
        if todo and plain("".join(seen[heard:])).rstrip().endswith(todo[0][0]):
            heard = len(seen); p.write(todo.pop(0)[1])
    if p.isalive(): p.terminate(force=True); return None, plain("".join(seen)), todo
    time.sleep(0.5)
    return p.exitstatus, w.clean(plain("".join(seen))), todo


def plain(text): return re.sub(r"\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\x1b\[[0-9;?]*[A-Za-z]|\x1b[=>]", "", text)


def text(w, path):
    try: return open(os.path.join(w.root, path), encoding="utf-8").read()
    except OSError: return None


def check(what, name, moves, args, answers, holds):
    """The Go program shows what the Blood one is measured by."""
    global bad
    found = {}
    for who in ("go", "blood"):
        w = World(who, "terminal-" + name)
        for move in moves: move(w)
        code, screen, left = talk(w, args, answers)
        found[who] = (bool(holds(w, code, screen, left)), code, screen, left)
    bad += not found["blood"][0]
    print("ok   " if found["blood"][0] else "WRONG", what, "" if found["go"][0] else "(not so in Go)", flush=True)
    for who, (held, code, screen, left) in found.items():
        if not held: print(f"--- {who}: exit {code}, not asked: {left}\n{screen}", flush=True)


MACHINE = "home/.config/aqt-rig/machine.yaml"
two = src("rig.ts", 'import { profile, rig } from "aqt-rig"\nexport default rig({ profiles: { a: profile("windows", (m) => { m.text("~/.a", "1") }), b: profile("windows", (m) => { m.text("~/.b", "1") }) }, default: {} })\n')
init = ["init", "--no-timer"]
check("init asks for a profile until one is named", "pick", [two], init, [("[a]:", "c\r\n"), ("[a]:", "b\r\n")],
      lambda w, code, screen, left: code == 0 and not left and text(w, "home/.b") == "1" and "profile: b" in text(w, MACHINE))
for key, name in (("\x03", "Ctrl-C"), ("\x1a\r\n", "end of input")):
    check(f"{name} at that question saves nothing", "leave", [two], init, [("[a]:", key)], lambda w, code, screen, left: code not in (0, None) and text(w, MACHINE) is None)
way = [src("a/b", "hi"), cfg('m.link("~/.d", "a"); m.text("~/.c", "x")'), put(".d", "mine"), put(".c", "mine")]
check("a no keeps what is in the way", "way", way, ["apply"], [("[y/N]", "n\r\n")], lambda w, code, screen, left: code == 0 and not left and text(w, "home/.d") == "mine" and text(w, "home/.c") == "mine")
check("a yes moves it aside", "way", way, ["apply"], [("[y/N]", "yes\r\n")], lambda w, code, screen, left: code == 0 and not left and text(w, "home/.d/b") == "hi" and text(w, "home/.c") == "x")
check("Ctrl-C keeps it too", "way", way, ["apply"], [("[y/N]", "\x03")], lambda w, code, screen, left: code not in (0, None) and text(w, "home/.d") == "mine")
values = [src(".env.schema", "# The address in commits\n# @required @sensitive=false\nMAIL=\n# @required @sensitive\nTOKEN=\n"), src(".gitignore", ".env.local\n.rig/\n"),
          cfg('m.text("~/.a", env.MAIL)\nm.text("~/.t", env.TOKEN)'), clone]
check("init downloads after a yes, asks for values and shows no secret", "values", values, init, [("[y/N]:", "y\r\n"), ("MAIL:", "me@x é\r\n"), ("TOKEN:", "s3cret-word\r\n")],
      lambda w, code, screen, left: code == 0 and not left and "The address in commits" in screen and "s3cret" not in screen and text(w, "home/.a") == "me@x é" and text(w, "home/.t") == "s3cret-word")
late = 'start "" /b cmd /c "ping -n 6 127.0.0.1 >nul & echo late>%USERPROFILE%\\.late"'
slow = lambda w: write(os.path.join(w.root, "bin", "mise.cmd"), MISE.replace("(echo progress 1>&2", "(echo progress 1>&2 & " + late + " & ping -n 30 127.0.0.1 >nul").replace("\n", "\r\n"))
check("Ctrl-C in an upgrade ends it and what it started", "upgrade", [src("rig.yaml", "upgrade:\n  every: daily\n  managers: [mise]\n"), slow], ["upgrade"], [("upgrading", "\x03")],
      lambda w, code, screen, left: code not in (0, None) and not left and not time.sleep(8) and not any(os.path.exists(os.path.join(w.home, name)) for name in (".up", ".late")))
sys.exit(bad > 0)
