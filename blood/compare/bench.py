#!/usr/bin/env python3
"""Compare Linux Rig releases on the same host and disk. Needs Python 3, Git and cc.

python3 blood/compare/bench.py go=/path/to/go/aqt-rig blood=/path/to/blood/aqt-rig rust=/path/to/rust/aqt-rig

Use --scratch to choose a folder outside a Git checkout. --json keeps every
observation as [wall ms, peak RSS MiB, CPU ms]. Each executable gets its own
temporary home. Only run this with trusted executables.
"""
import argparse
import json
import math
import os
from pathlib import Path
import shutil
import statistics
import subprocess
import sys
import tempfile

# A fork starts with the parent's resident memory. Keep the parent small enough
# that it doesn't set the peak for the program we measure.
TIMER = r"""
#define _GNU_SOURCE
#include <sys/wait.h>
#include <time.h>
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>
#include <fcntl.h>
#include <sys/resource.h>

int main(int argc, char **argv) {
    if (argc < 2) return 2;
    int fd = open("output", O_WRONLY | O_CREAT | O_TRUNC, 0600);
    if (fd < 0) return 3;
    struct timespec begin, end;
    struct rusage usage;
    int status;
    clock_gettime(CLOCK_MONOTONIC, &begin);
    pid_t pid = fork();
    if (pid == 0) {
        if (dup2(fd, STDOUT_FILENO) < 0 || dup2(fd, STDERR_FILENO) < 0) _exit(126);
        close(fd);
        execv(argv[1], argv + 1);
        _exit(127);
    }
    if (pid < 0 || wait4(pid, &status, 0, &usage) < 0) return 4;
    clock_gettime(CLOCK_MONOTONIC, &end);
    double wall = (end.tv_sec - begin.tv_sec) * 1e3 + (end.tv_nsec - begin.tv_nsec) / 1e6;
    double cpu = (usage.ru_utime.tv_sec + usage.ru_stime.tv_sec) * 1e3
               + (usage.ru_utime.tv_usec + usage.ru_stime.tv_usec) / 1e3;
    printf("%.3f %.3f %.3f\n", wall, usage.ru_maxrss / 1024., cpu);
    return WIFEXITED(status) ? WEXITSTATUS(status) : 125;
}
"""

CASES = {
    "plan": ["plan", "main"],
    "apply": ["apply"],
    "changed": ["apply"],
    "500 keys": ["apply"],
    "status": ["status", "--json"],
    "diff": ["diff", "--json"],
    "sync dry": ["sync", "--dry-run", "--json"],
    "sync": ["sync", "--json"],
}


def settings(version, large):
    return {f"k{k}": k for k in range(500)} if large else {"enabled": True, "value": version}


def declare(repo, version=0, large=False):
    data = settings(version, large)
    (repo / "rig.ts").write_text(
        'import { rig, profile } from "aqt-rig";\n'
        'export default rig({ profiles: { main: profile("linux", (m) => { '
        f'm.text("~/.text", "v{version}"); m.json("~/.data.json", {json.dumps(data)}); '
        '}) }, default: { linux: "main" } });\n'
    )


def fixture(root, binary, case, timer):
    home, repo = root / "home", root / "repo"
    tools = home / ".local/bin"
    tools.mkdir(parents=True)
    repo.mkdir()
    program = root / "aqt-rig"
    shutil.copy(binary, program)
    for name in ("mise", "brew", "winget", "systemctl", "loginctl", "at", "crontab"):
        stub = tools / name
        stub.write_text("#!/bin/sh\nexit 3\n")
        stub.chmod(0o700)
    env = dict(HOME=str(home), USERPROFILE=str(home), TMPDIR=str(root),
               LANG="C.UTF-8", USER="benchmark", PATH=f"{tools}:/usr/bin:/bin",
               GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1",
               GIT_CEILING_DIRECTORIES=str(root))
    (repo / "rig.yaml").write_text("upgrade:\n  managers: []\n")
    (repo / ".gitignore").write_text(".rig/\n")
    declare(repo, large=case == "500 keys")
    if case != "changed":
        for args in (["init", "-q", "-b", "main"], ["add", "-A"],
                     ["-c", "user.name=Tester", "-c", "user.email=t@example.org", "commit", "-qm", "initial"]):
            subprocess.run(["git", *args], cwd=repo, env=env, check=True, timeout=30)

    def invoke(command, version=0):
        if version and case == "changed":
            declare(repo, version)
        result = subprocess.run([timer, program, "--repo", repo, "--home", home, *command],
                                cwd=root, env=env, stdin=subprocess.DEVNULL,
                                capture_output=True, text=True, timeout=30)
        output = (root / "output").read_text()
        if result.returncode:
            raise RuntimeError((binary, command, result.returncode, result.stderr, output[-800:]))
        if command[0] == "apply":
            expected = version if case == "changed" else 0
            if (home / ".text").read_text() != f"v{expected}":
                raise RuntimeError(f"{binary} did not apply version {expected}")
            actual = json.loads((home / ".data.json").read_text())
            if actual != settings(expected, case == "500 keys"):
                raise RuntimeError(f"{binary} did not apply the JSON settings")
        elif command[0] == "plan":
            if "~/.text" not in output or "~/.data.json" not in output:
                raise RuntimeError(f"{binary} gave an incomplete plan")
        elif command[0] == "status":
            if "apply" not in json.loads(output):
                raise RuntimeError(f"{binary} gave an incomplete status")
        elif command[0] == "diff":
            if json.loads(output)["result"]["files"]:
                raise RuntimeError(f"{binary} found unexpected changes")
        else:
            sync = json.loads(output)["result"]
            if sync["sync"]["state"] != "ok" or sync["dry_run"] != ("--dry-run" in command):
                raise RuntimeError(f"{binary} failed sync")
        return list(map(float, result.stdout.split()))

    invoke(["apply"])
    return invoke


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("programs", nargs="+", metavar="NAME=PATH")
    parser.add_argument("--rounds", type=int, default=30)
    parser.add_argument("--json", type=Path)
    parser.add_argument("--scratch", type=Path, default=Path(tempfile.gettempdir()))
    options = parser.parse_args()
    if sys.platform != "linux" or options.rounds < 1:
        parser.error("Use Linux and a positive number of rounds")
    if options.json and options.json.exists():
        parser.error(f"{options.json} already exists")
    programs = {}
    for pair in options.programs:
        name, _, raw = pair.partition("=")
        if not name or name in programs or not Path(raw).is_file() or not os.access(raw, os.X_OK):
            parser.error(f"Expected a unique NAME=EXECUTABLE, got {pair!r}")
        programs[name] = Path(raw).resolve()
    data = {}
    warmups = min(5, options.rounds)
    with tempfile.TemporaryDirectory(prefix="rig-compare-", dir=options.scratch.resolve()) as folder:
        root = Path(folder)
        timer = root / "measure"
        subprocess.run(["cc", "-x", "c", "-O2", "-o", timer, "-"], text=True, input=TIMER, check=True)
        print(f"Linux · {options.rounds} measurements after {warmups} warmups per binary")
        print(f"{'case':<12} {'binary':<10} {'p50 ms':>8} {'p95 ms':>8} {'peak MiB':>9} {'CPU ms':>8}")
        for case, command in CASES.items():
            with tempfile.TemporaryDirectory(dir=root) as work:
                runs = {name: fixture(Path(work) / str(i), path, case, timer)
                        for i, (name, path) in enumerate(programs.items())}
                values = {name: [] for name in programs}
                order = list(programs)
                for i in range(warmups + options.rounds):
                    for name in order:
                        observation = runs[name](command, i + 1)
                        if i >= warmups:
                            values[name].append(observation)
                    order = order[1:] + order[:1]
                data[case] = values
                for name, results in values.items():
                    wall, rss, cpu = zip(*results)
                    median = statistics.median
                    p95 = sorted(wall)[math.ceil(len(wall) * 0.95) - 1]
                    print(f"{case:<12} {name:<10} {median(wall):8.2f} {p95:8.2f} {median(rss):9.2f} {median(cpu):8.2f}", flush=True)
    if options.json:
        with options.json.open("x") as output:
            json.dump(data, output)


if __name__ == "__main__":
    main()
