import { onPath, shell, vars, type Machine } from "aqt-rig";

export interface BaseOptions {
  /** How long an agent's shell command may run. */
  readonly bashTimeoutMs?: number;
}

// Every machine: the editor settings, git's settings, npm's, and the keys of Claude's settings this
// repo decides. A module is a function that makes calls on the machine; paths in the repo start at
// its root.
export function base(m: Machine, { bashTimeoutMs = 120_000 }: BaseOptions = {}) {
  m.link("~/.editorconfig", "base/editorconfig");

  // The hand-written ~/.gitconfig includes this file, which aqt-rig writes whole for this machine.
  m.link("~/.gitconfig", "base/gitconfig");
  m.gitconfig("~/.config/git/machine.gitconfig", { user: { name: m.user, email: vars.GIT_EMAIL } });
  if (m.os === "windows") m.gitconfig("~/.config/git/machine.gitconfig", { core: { autocrlf: true } });

  // aqt-rig writes ~/.npmrc whole from these keys.
  m.ini("~/.npmrc", { fund: false, "update-notifier": false });

  // The app's own file, with these keys set. Claude keeps every other key it writes.
  m.json("~/.claude/settings.json", {
    env: { BASH_DEFAULT_TIMEOUT_MS: String(bashTimeoutMs) },
    attribution: { commit: "", pr: "" },
  });

  m.step("git", { check: onPath("git"), run: shell`echo "install git with your package manager"` });

  // .env.local decides how this machine signs, so only the machine can decide this.
  m.when(vars.GIT_SIGNING_FORMAT.is("ssh"), () => {
    m.gitconfig("~/.config/git/machine.gitconfig", { gpg: { format: "ssh" } });
  });
}
