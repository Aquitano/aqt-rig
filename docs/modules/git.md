# The `git` module

`gitIdentities()` gives the repositories below a folder another name, email or signing key.

```sh
aqt-rig module add git
aqt-rig env add WORK_EMAIL --public
```

```ts
gitIdentities(m, {
  work: { under: ["~/work", "~/archive/work"], email: env.WORK_EMAIL },
  client: { under: "~/work/client", name: "A. Developer", email: env.CLIENT_EMAIL, signingKey: env.CLIENT_KEY_ID },
});
```

Call it once, after the `m.gitconfig("~/.gitconfig", ...)` with your default identity. It needs a `~/.gitconfig` that aqt-rig writes, not a linked one.

- The most specific folder wins, so `client` overrides `work` above. Everywhere else the default applies.
- git compares the folder of the `.git` directory. A linked worktree outside `~/work` still gets the work identity when its main repository is inside.
