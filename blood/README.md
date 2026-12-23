# aqt-rig in Blood

The whole of aqt-rig in [Blood](https://blood-lang.org), with every command of the Go program in the rest of this repository. `docs/spec.md` holds for both. Both read and write the same state, so a machine can go from one to the other and back.

It runs on Linux (x64 and ARM), Windows (x64) and Macs with Apple silicon. Intel Macs and Alpine Linux still need the Go program. The releases are still the Go program: nothing builds or ships this one yet but the workflow `blood.yml`.

## Build and test

It needs Blood 0.0.19 and Clang 16 or later. From the root of the repository:

```sh
blood pkg fetch
blood check
blood test --engine native
blood build aqt_rig.main -o aqt-rig
```

`blood/release.sh 0.27.0 aqt-rig` builds a release. A build without a version calls itself `dev` and passes every pin. On Linux the program needs the glibc of the machine that built it or a newer one, and on a Mac it needs macOS 15.

### Against the Go program

The scripts in `compare/` hold the two programs against each other. `blood.yml` runs them on every system for each pull request that touches this folder.

- `stories.py` runs both on twin homes, with a stand-in for the scheduler, and compares all they leave.
- `terminal.py` answers the questions of the Blood program at a terminal.
- `real.sh` and `real.ps1` use the real launchd, systemd or Task Scheduler. They change the machine, so they are for the runners of GitHub only.

### Windows

Blood 0.0.19 has no download for Windows. The workflow builds its compiler from the tag, keeps it, and then builds and tests aqt-rig with it. The files it uses are in `windows/`:

- `env.ps1` finds Visual Studio and LLVM, and `packages.ps1` fetches the packages of `package.lock`.
- `link.ps1` makes one `.exe` without other files from what `blood build aqt_rig.main --emit ir --target x86_64-pc-windows-msvc` writes, which Linux can write too.

A path from the file system has `\` on Windows, as in the Go program, and a path of the repo or below `~` has `/` everywhere. `paths.blood` is the only place that knows the difference. What Blood cannot do there is C in `engine/host.c`.

## Where things are

Every file is in the one namespace `aqt_rig`, so a function is called by its name from anywhere and a name exists once. The folders group the files by task:

```
cli/       main.blood runs one command; commands.blood has the flags and the help; one file per command
config/    what the repo says: rig.ts, rig.yaml, machines.yaml, machine.yaml, and every check of it
home/      apply: links, generated files, steps, skills, and the records that let aqt-rig give things back
values/    .env.schema and Varlock, and which values are secret
sync/      git, the sync rules, and the hook that checks a push
status/    status, the report to a hub, and the extensions that run after a command
library/   modules, the example repo and the agent skill that ship inside the binary
editor/    .rig/aqt-rig.ts and the program TypeScript asks for the types of data files
machine/   programs, files, downloads, the timer and package upgrades
engine/    the C between Blood and QuickJS, what Blood lacks on each system, and the files the binary holds
compare/   the comparison with the Go program
windows/   the build on Windows
vendor/    QuickJS-ng 0.18.0 with the changes of aqt-rig.patch
```

A test stands beside the file it tests, as `<name>_tests.blood`.

## How apply decides

1. `engine.blood` runs `rig.ts` and gives a list of calls. `check.blood` and `skills.blood` find the problems, and one problem stops the run.
2. `choice.blood` takes the profile of this machine, and `known.blood` fills in its values.
3. `rule.blood` is the one rule for every value in a file: it compares what is there, what aqt-rig last wrote and what the profile wants. It reads and writes nothing.
4. `generated.blood` and `links.blood` make that so. The record is saved before the change, and what was there is kept before it is replaced. A run that is killed at any point can go on.

## What holds everywhere

- `needs { ... }` says what a function may touch. One that needs nothing only computes. Tests give their own `Prompter` or `Applier` in place of the real one.
- A failure is a value in `fails { ... }`. `Problem` has a file and a line, `Trouble` a reason, and `Stop` ends a command with its exit code.
- `replace_file` in `disk.blood` is the only way a file is written that must survive a power cut.
- Whatever decides that something goes away asks `look_for` and `list_names`, which fail where a folder cannot be read. `exists_at` and `names_in` answer "nothing" there.
- `start_program` in `run.blood` is the only way a program starts: it has a time limit, and its children end with it.

## The JavaScript engine

`engine.c` compiles and runs the modules of a repo with no access to files, network or clock. `typescript.h` is part of QuickJS's parser. The parser reads past a type where one may stand, so the code runs as written and an error has the line and column of the source. TypeScript that has code of its own, such as an enum, is refused with the reason. `rig.ts` cannot test a value that only the machine knows: `if (env.WORK)` fails and says to use `m.when`.

To move to a newer QuickJS, replace the two files in `vendor/quickjs`, apply `aqt-rig.patch` and run the tests.
