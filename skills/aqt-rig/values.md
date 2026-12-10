# Values and secrets

`rig.ts` reads every value of the machine as `env.NAME`, and aqt-rig gets each from Varlock. `.env.schema` declares them. Every value is sensitive unless the schema marks it `@sensitive=false`.

## The files

| File | Holds | In git |
|---|---|---|
| `.env.schema` | every value: name, type, description, decorators, maybe a default | committed |
| `.env.local` | this machine's own values | ignored |
| `.env.<profile>` | what every machine of a profile shares | committed |
| `.env.<profile>.local` | this machine's override of `.env.<profile>` | ignored |

The profile files count only when `.env.schema` starts with `# @currentEnv=$RIG_PROFILE`; aqt-rig runs Varlock with `RIG_PROFILE` set to the profile. Then `.env.<profile>` wins over `.env.local`, and `.env.<profile>.local` wins over both. A profile named `local` has no committed file, since `.env.local` is each machine's own.

A value only one profile needs is declared with `@required=forEnv(<profile>)`, so other profiles are not asked for it, as long as none of their calls use it. Guard such a call with `m.when` or give it `.or()`. `agents()` calls `m.skills`, which the build refuses inside `m.when`, so give that profile its own `agents()` call, or set `skills: false` on each agent inside the `m.when`. Prefer such a file or decorator over passing the value as a module argument.

Before anyone writes a `.env.<profile>.local`, `.gitignore` must ignore it. A repo made by an older `aqt-rig new` ignores only `.env.local`, so ask the owner to add `.env.*.local`, and check it with `git check-ignore .env.<profile>.local`. `validate`, `apply` and `diff` name such a file git does not ignore.

## Where a value may go

A sensitive value goes only into a file's content, never into a step's `env` or a condition of `m.when`. `apply` refuses it there, `validate` reports it on the line of the call, and its types refuse it too. A command's text holds no value at all: name a public value in the step's `env` (see `files.md`).

## Finding a missing or invalid value

Never read, print or edit `.env.local` or `.env.<profile>.local`, and never run `varlock load`. `varlock load --agent` still prints the first two characters of every sensitive value, followed by `▒▒▒▒▒`, and the whole of every public one. aqt-rig tells you what is wrong without showing a value:

- `status --json` lists each generated file that waits, as `waits-for-values` in `files.differ`.
- `aqt-rig apply --dry-run` prints a `values` line per problem: the name of a value that is required and has none, and for an invalid one, Varlock's message for a public value or only that it is invalid for a sensitive one.
- `aqt-rig validate` names the file and line that set an invalid value, in every profile.

A file that waits for values is not a failure. The apply that follows the fix renders it, and sync applies again on its own while files wait.

## Adding or fixing a value

1. Declare the name with `aqt-rig env add NAME`, with `--public` for a value output may show, such as an email, and commit `.env.schema`. It creates the schema when the repo has none, downloads Varlock when it is missing, and never takes a value, so never write a value yourself. When `validate` says a name is not in `.env.schema`, its `help:` line is this command.
2. For a value every machine of a profile shares and that is not secret, set it in `.env.<profile>`.
3. For a machine's own value, ask the owner to run `aqt-rig apply` at a terminal, which asks for each missing value and appends the answer to `.env.local`. It does not ask for a name `.env.local` already has a line for, even an empty one; then the owner fixes that line, as apply's hint says.
4. For a secret every machine shares, ask the owner to add it where `.env.schema` tells Varlock to read shared values, such as a Varlock plugin for a password manager. The owner sets that up and runs those tools.

An invalid value is fixed by the owner in the file `aqt-rig validate` names. A value in `.env.<profile>.local` wins over the other two files, so fixing those leaves its value in place.
