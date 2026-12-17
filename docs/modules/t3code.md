# The `t3code` module

`t3code()` sets options of [T3 Code](https://t3.codes) from your config repo. You install T3 Code yourself.

```sh
aqt-rig module add t3code
```

```ts
t3code(m, {
  agents: ["claude", "codex"],
  limits: { url: "https://models.example.ts.net", managementKey: env.MODELS_MANAGEMENT_KEY },
});
```

- `agents` lists which of `claude`, `codex` and `opencode` T3 Code offers, and turns the others of these three off. T3 Code starts each agent with the agent's own config, so the gateway of `agents()` holds here too.
- `limits` shows the usage limits of the logins in a CLIProxyAPI. The key is the `managementKey` of [`cliproxy()`](cliproxy.md).

T3 Code keeps every other key of `~/.t3/userdata/settings.json`. A key you stop setting stays as it is, so after dropping an option, change it in T3 Code's settings. The file with the management key goes when you drop `limits`.

T3 Code keeps the management key in `~/.t3/userdata/secrets/`, in a file of its own, and the module writes that file the way T3 Code does. T3 Code does not document this. It was checked against a 0.1.17 nightly. Restart T3 Code after you change the key, since it watches only its settings file.
