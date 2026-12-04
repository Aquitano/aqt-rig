// Each block holds one mistake. errors.txt is what `tsc -p . --pretty false` prints for this
// file, against the helpers of examples/config-repo-ts.
import { module, rig } from "../../../../examples/config-repo-ts/.rig/aqt-rig.ts";
import { module as baseModule, type Source } from "../../../../examples/config-repo-ts/.rig/types/base/$rig.ts";

const base = module(import.meta, {});

// A misspelt key in a module.
module(import.meta, { links: { "~/.editorconfig": "editorconfig" } });

// A step without run, and a step with a key steps do not have.
module(import.meta, { install: [{ name: "git" }] });
module(import.meta, { afterLink: [{ name: "git", run: "true", when: "linux" }] });

// A link whose source is not text, and a target outside the home folder.
module(import.meta, { link: { "~/.editorconfig": ["editorconfig"] } });
module(import.meta, { link: { "/etc/hosts": "hosts" } });

// A link and a template that are not in the module's folder, as base/$rig.ts types them.
baseModule(import.meta, { link: { "~/.editorconfig": "editorconfg" } });
baseModule(import.meta, { generate: { "~/.gitconfig": "gitconfig" } });

// A computed source, which tsc cannot check, and the same source as Source, which it takes.
const name = "gitconfig";
baseModule(import.meta, { generate: { "~/.gitconfig": name + ".template" } });
baseModule(import.meta, { generate: { "~/.gitconfig": (name + ".template") as Source } });

// A module without import.meta.
module({ link: {} });

// An OS that does not exist, a profile without use, and a profile that names a folder.
rig({ profiles: { lin: { os: "linus", use: [base] } } });
rig({ profiles: { lin: { os: "linux" } } });
rig({ profiles: { lin: { os: "linux", use: ["base"] } } });

// A default that names no profile, and one that names a profile for another OS.
rig({
  profiles: { lin: { os: "linux", use: [base] }, win: { os: "windows", use: [base] } },
  default: { linux: "linux", windows: "lin" },
});

// A value .env.schema does not declare, and one of the wrong type.
rig({ profiles: { lin: { os: "linux", use: [base], vars: { GIT_EMIAL: "me@example.com" } } } });
rig({ profiles: { lin: { os: "linux", use: [base], vars: { GIT_EMAIL: 42 } } } });

// A key rig() does not have.
rig({ profiles: {}, sync: { every: "1h" } });

// A skill that does not exist under requires.
rig({ profiles: {}, skills: { requires: { "pdf-tool": "pdftotext" } } });

// TypeScript that Node cannot run by removing its types, and a type imported as a value.
enum Shell { Zsh }
import { Step } from "../../../../examples/config-repo-ts/.rig/aqt-rig.ts";

// What tsc does not see: a key that arrives through a variable. aqt-rig build writes it into
// the lock file, and validate and apply report it there, on the line that exports the module.
const step = { name: "git", run: "true", when: "linux" };
export const late = module(import.meta, { install: [step] });
