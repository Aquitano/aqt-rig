# Typed data in rig.ts

Open the [small example](../examples/typed-data). YAML chooses a plan. The [TOML table](../examples/typed-data/plans.toml) defines the available plans.

```ts
import plans from "./plans.toml";
import preferences from "./preferences.yaml";

const selected: keyof typeof plans = preferences.plan;
```

Hover over `plans.pro.price` in TypeScript. Its type is the literal `12`. The table gives `selected` its two allowed names, `"free" | "pro"`. Add a third table to TOML and the type grows with it. There is no separate list of plan names.

## Try it

With a build of this version, run these from the example folder.

```sh
aqt-rig --repo . tools --install-tools auto
aqt-rig --repo . validate --require-types
aqt-rig --repo . plan lin
```

1. The plan shows `{"price": 12, "seats": 10}`. It writes nothing to your home.
2. Change `plan: pro` to `plan: free` in [preferences.yaml](../examples/typed-data/preferences.yaml). Run the plan again to see zero and one.
3. Try `plan: prro`. The editor and `validate` give TS2820 at the assignment in [rig.ts](../examples/typed-data/rig.ts) and suggest `pro`. A malformed TOML value produces RIG1 at the line in the TOML file.
4. Restore `plan: pro`. Adding a plan, renaming a key or changing a price requires no build.

## Enable the mapper in an existing config repo

New repos already use the [starter project](../examples/config-repo/tsconfig.json). On every machine, use a version of aqt-rig that supports data imports. Update the repo pin before sharing the first import.

Add `"contentMappers": [{ "package": "./.rig/mapper" }]` beside `compilerOptions` in `tsconfig.json`. Keep the `aqt-rig` path to `./.rig/aqt-rig.ts`. For JSON imports enable `resolveJsonModule`. The starter also enables `noUncheckedIndexedAccess` and `noImplicitReturns`. Those two checks are independent of data imports.

Run the first two commands above in that checkout. Keep `.rig/` ignored. The initial setup writes the helper, a small mapper manifest pointing at your local aqt-rig binary and a marker file that TypeScript uses to request repo types. Repeat setup if you move the binary or change versions. Existing projects without the mapper still get a snapshot when aqt-rig writes their helper.

## Set up your editor

Use the TypeScript **7.1.2** language server in a trusted workspace. The editor must allow content mappers and forward changes to their files, including those under `.rig/`. For an LSP client this means `initializationOptions.runExternalCode` and file watching. To see the same checks in a terminal, run `tsc --noEmit --runExternalCode --watch` with that version on PATH.

**Only allow external code in a checkout you trust.** The flag lets TypeScript start mapper programs. For this reason `validate` enables it only for a standalone, plain JSON project without comments, trailing commas, `extends` or project references, with aqt-rig as the sole mapper and its generated manifest intact. A repo discovered only from the current folder still gets a partial check.

## What stays current

- TypeScript sends the current TOML or YAML text to aqt-rig, including unsaved edits when the editor forwards them. The mapper gives TypeScript a virtual `as const` value. No generated declarations for individual data files are stored.
- When TypeScript opens the project, aqt-rig lists the repo files and skill directories and asks Varlock for the saved schema types. Varlock uses a private temporary directory under `.rig/` which aqt-rig removes after code generation. It needs Varlock when `.env.schema` exists. TypeScript derives the path and skill unions and the public and secret references. Changing a secret to public, or the reverse, requires saving the schema.
- Adding, renaming or removing a file or skill updates the editor without touching `rig.ts`. TypeScript 7.1 watches specific files. While the project is open the mapper watches directories and signals a change to the set of paths via `.rig/mapper/repo.aqt`. That file holds only a comment. If directory watches are unavailable or the editor drops events, reload the project or run a fresh check. In large repos the helper widens deep paths to keep the union within 1,000 entries.
- `validate` normally warns if it skips TypeScript. Use `validate --require-types` in CI, as new workflows do. A skipped check with no other problems then exits 3. A config error still exits 1. `plan`, `apply` and the pre-push build use the built-in engine without running the compiler.

## What to check

The mapper automatically checks the repo's optional `machines.yaml` against the profiles in the default export of `rig.ts`. Try adding this file to the small example.

```yaml
laptop: liin
```

TypeScript suggests `lin` on the YAML line. Change the assignment to `lin`, then rename the profile in `rig.ts` and the error comes back. No import or extra list of profiles is needed. Leave the profile names inferred. Annotating the default export as `Rig` hides the individual names from TypeScript. `validate` still checks the saved assignments in Go, even without TypeScript.

In the [starter module](../examples/config-repo/modules/base.ts), `timeouts satisfies Record<Machine["os"], number>` checks that every supported OS has a number. A missing Windows timeout is an error.

`satisfies` checks an expected shape and keeps the inferred literals. An imported object can still have extra keys. See [checking agent settings](modules/agents.md#check-settings-while-editing) to catch extra top-level keys in imports and get current Claude and Codex suggestions.

## Data rules

Use a default import with an explicit relative path. The engine reads repo files directly. No npm package or Node loader is needed. This applies to `rig.ts` and its modules. Extensions still run in Node.

- TOML, YAML and YML get readonly literal types. JSON uses TypeScript's built-in JSON support, so a numeric field has type `number`. The engine freezes imported data in all four formats. Copy it before making edits.
- Use UTF-8, a single YAML document with simple keys, and ordinary finite numbers in JavaScript's safe range. Quote larger identifiers. Dates are strings. Duplicate keys, YAML anchors, aliases and merges are rejected.
- Imports stay inside the checkout and cannot go through links, the Git directory, generated `.rig/` files or `node_modules`. Commit the data with its importing module. Sync holds back an unattended apply while an imported file differs from HEAD.
- Data is public config. Keep secrets in Varlock and use `env.NAME`. TypeScript cannot decide which machine has a value, which files exist at apply time, or which keys are safe to overwrite. Those checks stay in aqt-rig.
