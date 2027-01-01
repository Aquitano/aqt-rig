# Whole machines

`hosts.ts` declares Linux machines below the home folder by hostname: `host({ user }, ...modules)`. Each machine follows it on its own, from `aqt-rig-host.timer` as root. It is separate from `rig.ts` and its sync.

## Changing a machine

1. Read `hosts.ts` and the modules it imports. Use a module of `lib/system` first (`aqt-rig module add system` copies it), and give it options instead of editing the copy. Write what it does not cover as a module of the repo.
2. A module is `auto(name, (s) => { ... })` or `hold(name, (s) => { ... })`. Choose `hold` for SSH, the firewall, networking, Docker, drivers, sudo and whatever stops running programs or can lock the owner out. Say in your report which one you chose.
3. Prefer `s.packages`, `s.file`, `s.service`, `s.dropIn` and `s.sysctl`. Write `s.step` only for the rest. Its `check` must fail until `run` ended completely, so that an interrupted step runs again.
4. Run `aqt-rig validate` and `aqt-rig host list`, then commit.

The machine takes in only commits that a trusted key signed. Releasing one is the owner's decision, since it runs as root there. Never sign for the machines, edit `/etc/aqt-rig/allowed_signers` or run `aqt-rig host setup` or `host apply` unless the owner asks for exactly that.

## Reading `host` in `status --json`

`aqt-rig host status` needs no root. `commit`, `subject` and `checked_at` belong to the last run.

- `waiting` lists modules with changes that wait. Show them to the owner, who runs `sudo aqt-rig host plan` and `sudo aqt-rig host apply`.
- `failed` lists modules with the reason. The next run tries again. `journalctl -u aqt-rig-host` has the earlier runs.
- `problems[].code` is an open set:

| Code | Meaning | What to do |
|---|---|---|
| `offline` | The remote did not answer. | Nothing. The next run tries again. |
| `unsigned` | The branch changes files of `hosts.ts`, and no trusted key signed that or a commit after it. | Tell the owner, who signs a commit on top. |
| `config-invalid` | The newest signed commit does not build. The machine stays on the one before. | Fix it with `aqt-rig validate`. |
| `rig-version` | The pin asks for another release than `/usr/local/bin/aqt-rig`. | The owner runs `host setup` with that release. |
| `update-refused` | The branch no longer holds the commit the machine follows, or signatures cannot be checked. | Tell the owner. Never rewrite the history. |
| `fetch-failed`, `checkout-failed` | git failed on the machine. | Read the message. |

Exit codes of `host sync`, `apply` and `status`: 0 in step, 1 something failed, 3 something waits for a person.
