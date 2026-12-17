import { type Machine, type Secret, type Val, type Var } from "aqt-rig";

type Agent = "claude" | "codex" | "opencode";

export interface T3codeOptions {
  /** The coding agents T3 Code offers; it turns off the others of these three. Left out, T3 Code decides. */
  readonly agents?: readonly Agent[];
  /** The CLIProxyAPI T3 Code shows the usage limits of: its address and the managementKey of cliproxy(). */
  readonly limits?: { readonly url: Val<string>; readonly managementKey: Secret<string> | Var<string> };
}

const agentNames: readonly Agent[] = ["claude", "codex", "opencode"];

/** Sets which agents T3 Code offers and where it reads usage limits. */
export function t3code(m: Machine, { agents, limits }: T3codeOptions) {
  const unknown = agents?.find((agent) => !agentNames.includes(agent));
  if (unknown !== undefined) throw new Error(`t3code(): agents takes claude, codex and opencode, not ${unknown}`);
  // T3 Code reads the key when its settings change, so the key comes first.
  if (limits) m.text("~/.t3/userdata/secrets/usage-limit-source-Y2xpcHJveHk.bin", limits.managementKey);
  m.json("~/.t3/userdata/settings.json", {
    providerInstances: agents && {
      claudeAgent: { driver: "claudeAgent", enabled: agents.includes("claude") },
      codex: { driver: "codex", enabled: agents.includes("codex") },
      opencode: { driver: "opencode", enabled: agents.includes("opencode") },
    },
    // T3 Code keeps the key itself in a file of its own, and shows this in its place.
    usageLimitSources: limits && { cliproxy: { kind: "cliproxy", label: "CLIProxyAPI", url: limits.url, managementKey: "••••••" } },
  });
}
