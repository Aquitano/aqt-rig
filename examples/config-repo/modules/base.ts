import { env, onPath, shell, type Machine } from "aqt-rig";
import timeouts from "../base/timeouts.toml";

const bashTimeoutMs = timeouts satisfies Record<Machine["os"], number>;

// Every machine: the editor settings, git's settings, npm's, and the keys of Claude's settings this
// repo decides. A module is a function that makes calls on the machine; paths in the repo start at
// its root.
export function base(m: Machine) {
  m.link("~/.editorconfig", "base/editorconfig");

  // aqt-rig writes ~/.gitconfig whole for this machine, so git config --global edits that file and
  // never the repo. It includes the settings every machine shares, which stay hand-written.
  m.link("~/.config/git/shared.gitconfig", "base/gitconfig");
  m.gitconfig("~/.gitconfig", {
    include: { path: "~/.config/git/shared.gitconfig" },
    user: { name: m.user, email: env.GIT_EMAIL },
  });
  if (m.os === "windows") m.gitconfig("~/.gitconfig", { core: { autocrlf: true } });

  // aqt-rig writes ~/.npmrc whole from these keys.
  m.ini("~/.npmrc", { fund: false, "update-notifier": false });

  // The app's own file, with these keys set. Claude keeps every other key it writes.
  const timeout = bashTimeoutMs[m.os];
  if (!Number.isSafeInteger(timeout) || timeout <= 0) {
    throw new Error(`base/timeouts.toml needs a positive integer for ${m.os}`);
  }
  m.json("~/.claude/settings.json", {
    env: { BASH_DEFAULT_TIMEOUT_MS: String(timeout) },
    attribution: { commit: "", pr: "" },
  });

  m.step("git", { check: onPath("git"), run: shell`echo "install git with your package manager"` });
}
