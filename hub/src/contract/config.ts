import { Schema } from "effect";
import { commit, list, machineId, record } from "./core.ts";

const repoFile = record({ path: Schema.String, sha: commit });
export type RepoFile = typeof repoFile.Type;

const changeFields = {
  number: Schema.Int,
  path: Schema.String,
  url: Schema.String,
  branch: Schema.String,
  state: Schema.Literals(["open", "closed", "merged"]),
  merge: Schema.NullOr(commit),
};
export const change = record(changeFields);
export type Change = typeof change.Type;

const machines = list(machineId);
export const catalog = record({
  repo: Schema.String,
  base: commit,
  files: list(repoFile),
  changes: list(record({ ...changeFields, applied: machines, checkedOut: machines, unknown: machines })),
});
export type Catalog = typeof catalog.Type;

export const maxText = 256 * 1024;
export const edit = record({
  base: commit,
  path: Schema.String.check(Schema.isMinLength(1), Schema.isMaxLength(512)),
  text: Schema.String.check(Schema.isMinLength(1), Schema.isMaxLength(maxText)),
});
export type Edit = typeof edit.Type;
