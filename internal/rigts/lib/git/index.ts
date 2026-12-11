import type { HomePath, Machine, Secret, Val } from "aqt-rig";

type Field = Val<string> | Secret;

export interface GitIdentity {
  /** One or more folders that contain repositories. A nested folder takes precedence. */
  readonly under: HomePath | readonly [HomePath, ...HomePath[]];
  readonly email: Field;
  readonly name?: Field;
  readonly signingKey?: Field;
}

/** Call after the default user settings in ~/.gitconfig. Git chooses an identity for each repository. */
export function gitIdentities(m: Machine, identities: Readonly<Record<string, GitIdentity>>) {
  const includes = new Map<string, { root: string; path: HomePath }>();
  const match = m.os === "windows" ? "gitdir/i" : "gitdir";
  for (const [id, { under, email, name, signingKey }] of Object.entries(identities)) {
    if (!/^[a-z0-9][a-z0-9_-]*$/.test(id)) throw new Error(`gitIdentities(): use a lowercase name such as work or client-1 for ${id}`);
    const path: HomePath = `~/.config/git/identities/${id}.gitconfig`;
    const folders = typeof under === "string" ? [under] : under;
    if (!folders?.length || !email) throw new Error(`gitIdentities(): ${id} needs at least one folder under ~/ and an email`);
    for (const folder of folders) {
      const root = folder.replace(/\/$/, "");
      if (!root.startsWith("~/") || /[\\*?\[\]\0\r\n]/.test(root) || root.split("/").some((part) => !part || part === "." || part === "..")) {
        throw new Error(`gitIdentities(): ${id} needs a literal folder under ~/ such as ~/work`);
      }
      const key = m.os === "windows" ? root.toLowerCase() : root;
      if (includes.has(key)) throw new Error(`gitIdentities(): ${folder} has more than one identity`);
      includes.set(key, { root, path });
    }
    m.gitconfig(path, { user: { name, email, signingKey } });
  }
  // Git reads matching includes in file order. Put the most specific ones last.
  for (const { root, path } of [...includes.values()].sort((a, b) => a.root.length - b.root.length)) {
    m.gitconfig("~/.gitconfig", { includeIf: { [`${match}:${root}/`]: { path } } });
  }
}
