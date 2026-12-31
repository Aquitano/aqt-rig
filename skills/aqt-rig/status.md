# Reading status and --json

## `aqt-rig status --json`

It never fetches and changes nothing, and exits 0 whenever it can read the state. Read these keys:

- `health.verdict` is `ok`, `attention` or `failing`. `health.findings` lists what needs a person, worst first, each with a `severity`, a stable `code` and a `message`. Start with the first finding, look up its code in `codes.md`, then read the part of the document it names.
- `sync.state` and `sync.reason` (`code`, `message`, `files`): how the last sync ended and why it stopped.
- `repo.unpushed`, `repo.behind` and `repo.unpushed_own_skills_only`: the checkout compared with the remote as of the last fetch. `repo.local_only` is true when the repo has no remote, which is no fault.
- `waiting.files`: changed files sync leaves alone, each with `path` and `why`.
- `waiting.secrets` is there only when a skill or marked file holds what looks like a token or private key, each with `path`, `line` and `kind`. Sync commits none of that skill or file until it is gone. Never commit it to get past this. Tell the owner, who takes it out, or commits it when it is an example.
- `apply.state`, `apply.failed`, `apply.in_the_way` and `apply.undo_waiting`. `apply.changes` is what the last apply changed, as `steps`, `links`, `skills` and `files`. It covers that one run, and only when it applied this checkout, so a quiet run after a busy one, or a run of another checkout, shows none.
- `files.differ`: the generated files that differ from what the profile wants, each with `difference`.
- `skills.agents`: per agent folder, how many skills are linked and `not_linked`, each with `why`.
- `timer.state`, and on Linux `timer.linger`.
- `upgrade.state`.
- `self_upgrade` is there only when the timer's sync could not install the aqt-rig release the pin asks for: its `release`, `at` and `error`.
- `machine.profile`, `machine.aqt_rig_version`, `machine.aqt_rig_pin` and `machine.aqt_rig_pin_verdict`.

Every state, code and `why` is a set that `codes.md` lists. Most are closed. The few that are open say so there, with what an unknown value means. A `hint` or `message` is for people.

## Every other command

`validate --json` prints a list of problems, each with `file`, `line` and `message`. `why --json` prints its own document. Every other command prints one envelope. This example includes one display line.

```json
{
  "schema_version": 1,
  "command": "apply",
  "exit_code": 0,
  "lines": [{ "level": "warn", "label": "file", "text": "~/.app.json: kept a local setting" }],
  "result": {
    "dry_run": true,
    "profile": "devbox",
    "complete": true,
    "incomplete": [],
    "items": [{
      "kind": "file", "target": "~/.app.json", "path": "/home/user/.app.json",
      "action": "keep", "reason": "own-value",
      "keys": [{ "path": "effortLevel", "segments": ["effortLevel"], "outcome": "own-value" }]
    }],
    "waiting": null
  }
}
```

- `lines` are what the command prints for people, in order. `level` is `info`, `ok`, `warn` or `fail`. Act on `level` and `label`; `text` may change between releases.
- `result` is there for `apply`, `sync`, `upgrade`, `self-upgrade`, `timer`, `diff`, `new`, `init`, `profiles`, `plan`, `pin`, `skill install`, `skill print`, `completion` and the `module` commands. For `apply`, a dry run included, read the section below. For `sync`, check `dry_run`. A sync dry run never runs a full apply. When `init` or `sync` runs a full apply, read its decisions under `result.apply`. A sync with nothing else to apply checks only the JSON and TOML settings and puts back enforced keys, unless one of their targets still holds a link or a file of another kind that aqt-rig recorded: then it runs a full apply, reported under `result.apply`. Read that check under `result.settings`, a dry run included. It has the same keys as `result.apply`, but its `state`, `at` and `changes` are not saved, so `status --json` keeps the last full apply. For `--help` and `--version` it holds `text`.
- For `self-upgrade`, `from` and `to` are the releases, and `changed` says whether it installed `to`. Without a `result` it installed nothing.
- For `plan`, read `result.calls` for the declarations. Use `kind` to distinguish `link`, `file`, `step`, `clean` and `skills`. Each call lists the schema names it uses in `env`, when present. A link has a `source` and a `target`, and `sync` when true. With `--from`, read `result.changes` for the calls the target profile added, changed, removed or moved. The helper exports `ProfilePlan`, `PlannedCall` and `PlanComparison` for those results.
- `error` is there only when the command failed with an error. Check `error_code` independently. A version pin can block the command without an `error` string.
- Output of the programs a command runs, such as install steps and extensions, goes to standard error.

`exit_code` is the process's exit code; `codes.md` lists them.

## `aqt-rig apply --dry-run --json`

Check `exit_code` and `result.complete` first. A stopped run can have an empty list of items, and a real apply refused before it starts has the same keys as a dry run refused there, with `dry_run` false and `incomplete` `["stopped"]`.

- `result.items` lists each target the run decided, with `kind`, `target`, `path`, `action` and an optional `reason`. A target already as the profile wants has `action` `none`, so a dry run where every item is `none` changes nothing.
- A file that waits for values has `action` `wait`, `reason` `waits-for-values` and the names in `missing`.
- A file can keep a local key and still have `action` `update` for another key. Check each `keys[].outcome` and use `segments` to distinguish a literal dot from nesting.
- `result.complete` is false when a part was not evaluated, which `result.incomplete` names, such as `values-unread` in a repo that was not chosen. Then the items do not say all a real apply would do.
- The exit code stays 0 while files wait for values or Varlock gave none. Add `--require-values` to exit 3 then. Planned changes alone still exit 0, and a failure exits 1 even when files wait.
- A real `apply --json` gives the same keys and adds the `apply` part of `status --json`. Read what each target did from `items` either way.
- A codes list can grow. Act on the `action` or `outcome` beside an unknown `reason`, read an unknown key `outcome` as `failed`, and an unknown gap still makes `complete` false.

`codes.md` lists every `kind`, `action`, `reason`, key `outcome` and `incomplete` value.
