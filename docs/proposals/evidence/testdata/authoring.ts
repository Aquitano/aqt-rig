import { local, profile, rig, shell, sync, type Doc, type Machine, type Step } from "aqt-rig";
import { argus, type ArgusOptions } from "./lib/argus/index.ts";

const themes = ["dark", "light"] as const;
const prefs = {
  theme: sync("dark", themes), dimensions: local([1, 2]), note: null, debug: undefined,
} satisfies Doc<{ theme: "dark" | "light"; dimensions: readonly [number, number]; note: string | null; debug?: boolean }>;
const config = {
  url: "https://hub.example.org",
  projects: { rig: { repo: "~/code/aqt-rig", jobs: { test: { command: ["go", "test", "./..."] } } } },
} as const satisfies ArgusOptions;
type Job = keyof typeof config.projects.rig.jobs;
const valid: Job = "test";
// @ts-expect-error This project offers only test.
const invalid: Job = "build";
// @ts-expect-error The value must be one of the declared choices.
sync("dim", themes);

const run = shell`echo ok`;
type WithUndo = Omit<Step<"linux">, "undo" | "strictUndo"> & (
  | { readonly undo: NonNullable<Step<"linux">["undo"]>; readonly strictUndo?: boolean }
  | { readonly undo?: never; readonly strictUndo?: never }
);
const unsafe = { run, check: run, strictUndo: true } satisfies Step<"linux">;
// @ts-expect-error A step without undo cannot set strictUndo.
const invalidUndo: WithUndo = unsafe;
const validUndo: WithUndo = { ...unsafe, undo: run };
const validNoUndo: WithUndo = { run, check: run };

function sample(m: Machine) {
  m.json("~/prefs.json", prefs);
  m.step("missing", unsafe);
  argus(m, { ...config, slots: 65 });
  // @ts-expect-error arm64 alone misses the amd64 case.
  m.match(m.arch, { arm64: () => {} });
  // @ts-expect-error TOML cannot hold a null value.
  m.toml("~/prefs.toml", { comment: null });
  // @ts-expect-error The array as a whole owns its setting mode.
  m.json("~/prefs.json", { themes: [local("light")] });
}
export default rig({ profiles: { lin: profile("linux", sample) } });
