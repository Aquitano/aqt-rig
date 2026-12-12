# Reading status and --json

## `aqt-rig status --json`

It never fetches and changes nothing, and exits 0 whenever it can read the state. Read these keys:

- `health.verdict` is `ok`, `attention` or `failing`. `health.findings` lists what needs a person, worst first, each with a `severity`, a stable `code` and a `message`. Start with the first finding, look up its code in `codes.md`, then read the part of the document it names.
- `sync.state` and `sync.reason` (`code`, `message`, `files`): how the last sync ended and why it stopped.
- `repo.unpushed`, `repo.behind` and `repo.unpushed_own_skills_only`: the checkout compared with the remote as of the last fetch. `repo.local_only` is true when the repo has no remote, which is no fault.
- `waiting.files`: changed files sync leaves alone, each with `path` and `why`.
- `apply.state`, `apply.failed`, `apply.in_the_way` and `apply.undo_waiting`. `apply.changes` is what the last apply changed, as `steps`, `links`, `skills` and `files`. It covers that one run, and only when it applied this checkout, so a quiet run after a busy one, or a run of another checkout, shows none.
- `files.differ`: the generated files that differ from what the profile wants, each with `difference`.
- `skills.agents`: per agent folder, how many skills are linked and `not_linked`, each with `why`.
- `timer.state`, and on Linux `timer.linger`.
- `upgrade.state`.
- `machine.profile`, `machine.aqt_rig_version`, `machine.aqt_rig_pin` and `machine.aqt_rig_pin_verdict`.

Every state, code and `why` is a closed set that `codes.md` lists. A `hint` or `message` is for people.

## Every other command

`validate --json` prints a list of problems, each with `file`, `line` and `message`. `why --json` prints its own document. Every other command prints one envelope:

```json
{
  "schema_version": 1,
  "command": "apply",
  "exit_code": 0,
  "lines": [{ "level": "ok", "label": "link", "text": "~/.gitconfig: created" }],
  "result": {},
  "error": "the message of the error the command failed with"
}
```

- `lines` are what the command prints for people, in order. `level` is `info`, `ok`, `warn` or `fail`. Act on `level` and `label`; `text` may change between releases.
- `result` is there for `apply`, `sync`, `upgrade`, `timer`, `diff`, `new`, `init`, `profiles`, `plan`, `pin`, `skill install`, `skill print` and the `module` commands. For `apply` it holds the keys of the `apply` part of `status --json` plus `waiting`, the files that wait for values; a dry run of `apply` has no `result`. For `sync` it holds `sync`, as in `status --json`, and `apply` when sync applied. For `--help` and `--version` it holds `text`.
- For `plan`, read `result.calls` for the declarations. Use `kind` to distinguish `link`, `file`, `step`, `clean` and `skills`. Each call lists the schema names it uses in `env`, when present. A link has a `source` and a `target`, and `sync` when true. With `--from`, read `result.changes` for the calls the target profile added, changed, removed or moved. The helper exports `ProfilePlan`, `PlannedCall` and `PlanComparison` for those results.
- `error` is there only when the command failed with an error.
- Output of the programs a command runs, such as install steps and extensions, goes to standard error.

`exit_code` is the process's exit code; `codes.md` lists them.
