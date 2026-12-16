# Values and secrets

`rig.ts` reads every value of the machine as `env.NAME`, and aqt-rig gets each from Varlock. `.env.schema` declares them. Every value is sensitive unless the schema marks it `@sensitive=false`.

## The files

| File | Holds | In git |
|---|---|---|
| `.env.schema` | every value: name, type, description, decorators, maybe a default | committed |
| `.env.local` | this machine's own values | ignored |

`.env.local` wins over a default in `.env.schema`. `validate`, `apply` and `diff` name a `.env.local` that git does not ignore.

## Per profile or per machine

A constant that differs per profile is no value. Make it an argument of the module that uses it, and pass it from the profile in `rig.ts`, as the example does:

```ts
export function base(m: Machine, { bashTimeoutMs = 120_000 }: BaseOptions = {}) { ... }
win: profile("windows", (m) => base(m, { bashTimeoutMs: 600_000 }), codingAgents),
```

`aqt-rig plan win --from lin` then shows the difference, and tsc checks the argument's type.

A value that only some profiles read, such as a token only the `devbox` profile needs, is `@optional` in `.env.schema`. `apply` asks every machine for a required value that has none, but asks for an optional one only when a call of the machine's profile reads it without `.or()`.

A value one machine may override is `@optional` in `.env.schema` and reads as `env.NAME.or(<default>)` in the module. That machine sets it in its `.env.local`, and every other machine gets the default. A required value is asked of every machine, so `.or()` gives its default only to an optional one.

aqt-rig supports no `.env.<profile>` or `.env.<profile>.local` file and gives Varlock no `RIG_PROFILE`. While the header of `.env.schema` keeps a `# @currentEnv=$RIG_PROFILE` line, aqt-rig reads no value at all: every file or step that reads one waits, and `apply` asks for nothing. `validate` names that line and each leftover file. Move each value of such a file into a module argument of that profile, or into `.env.local` for a single machine. Then delete the file, the header line and the `RIG_PROFILE` item, and write `@optional` in place of `@required=forEnv(<profile>)`.

## Where a value may go

A sensitive value goes only into a file's content, never into a step's `env` or a condition of `m.when`. `apply` refuses it there, `validate` reports it on the line of the call, and its types refuse it too. A command's text holds no value at all: name a public value in the step's `env` (see `files.md`).

## Finding a missing or invalid value

Never read, print or edit `.env.local`, and never run `varlock load`. `varlock load --agent` still prints the first two characters of every sensitive value, followed by `▒▒▒▒▒`, and the whole of every public one. aqt-rig tells you what is wrong without showing a value:

- `status --json` lists each generated file that waits, as `waits-for-values` in `files.differ`.
- `aqt-rig apply --dry-run --json` lists the names required by each item with `reason` `waits-for-values` in `missing`. If `result.incomplete` includes `values-unread`, Rig could not load values. Check the repo selection and Varlock before asking for a value.
- `aqt-rig apply --dry-run` prints a `values` line per problem: the name of a value that is required and has none, and for an invalid one, Varlock's message for a public value or only that it is invalid for a sensitive one.
- `aqt-rig validate` names the file and line that set an invalid value.

A file that waits for values is not a failure. The apply that follows the fix renders it, and sync applies again on its own while files wait.

## Adding or fixing a value

A constant that every machine of a profile shares and that is not secret is no value: pass it as a module argument (see Per profile or per machine).

1. For a secret in 1Password, go to step 3 instead. Otherwise run `aqt-rig env add NAME` once per name and commit `.env.schema`. Pass the name and never a value. The command creates the schema and downloads Varlock if needed. A new variable is sensitive by default. A step environment or condition needs a public value. Use `--public` only for a value the owner allows output to show. The flag leaves an existing declaration unchanged.
2. For a machine's own value, ask the owner to run `aqt-rig apply` at a terminal, which asks for each missing value and appends the answer to `.env.local`. It does not ask for a name `.env.local` already has a line for, even an empty one; then the owner fixes that line, as apply's hint says.
3. For a secret in 1Password, ask the owner for its reference, run `aqt-rig env add NAME --from op://<vault>/<item>/<field>` and commit `.env.schema`. If the schema declares `NAME` already, remove that declaration first, since `--from` leaves it as it is. The first one sets up Varlock's plugin. Each machine then needs the 1Password app with its `op` command, or a service account token as `OP_TOKEN` in `.env.local`, which the owner puts there. A machine whose timer should read the value needs the token. Never ask for the token or the value in chat.
4. For a secret every machine shares that is kept elsewhere, ask the owner to add it where `.env.schema` tells Varlock to read shared values, such as a Varlock plugin for a password manager. The owner sets that up and runs those tools.

An invalid value is fixed by the owner in the file `aqt-rig validate` names.
