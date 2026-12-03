import { module } from "../.rig/aqt-rig.ts";

// Paths on the right are relative to this file's folder.
export const base = module(import.meta, {
  install: [{ name: "git", run: 'echo "install git with your package manager"' }],
  link: { "~/.editorconfig": "editorconfig" },
  generate: { "~/.gitconfig": "gitconfig.template" },
});
