import { onPath, pwsh, shell, type Machine } from "aqt-rig";
import { tokenHelper, type Adapter } from "../adapter.ts";

export const codex: Adapter = {
  instructionsFile: "~/.codex/AGENTS.md",
  skillsDir: "~/.agents/skills",
  settingsFile: "~/.codex/config.toml",
  mcp(name, { url, token }, os) {
    // Codex runs the token helper with cmd.exe on Windows, which cannot run it.
    if (token && os === "windows") {
      throw new Error(`agents(): Codex on Windows cannot read the token of the MCP server ${name}; set mcp: false for codex there, or leave out the token`);
    }
    return { file: "~/.codex/config.toml", keys: { mcp_servers: { [name]: { url, ...(token && { http_headers_helper: tokenHelper(name) }) } } } };
  },
  gateway({ openai, key }) {
    if (!openai) return undefined;
    const auth = key ? { experimental_bearer_token: key } : { requires_openai_auth: true };
    return { file: "~/.codex/config.toml", keys: { model_provider: "gateway", model_providers: { gateway: { name: "gateway", base_url: openai, ...auth } } } };
  },
};

export function installCodex(m: Machine): void {
  // Without it the installer asks on the terminal whether to start Codex.
  const env = { CODEX_NON_INTERACTIVE: "1" };
  if (m.os === "windows") {
    const check = pwsh`if (-not (Get-Command codex -ErrorAction SilentlyContinue) -and -not (Test-Path "$env:LOCALAPPDATA/Programs/OpenAI/Codex/bin/codex.exe")) { exit 1 }`;
    m.step("codex-install", { env, check, run: pwsh`irm https://chatgpt.com/codex/install.ps1 | iex` });
  } else {
    // The installer adds ~/.local/bin to a shell's rc file, which may be a link into the repo, when PATH lacks it or holds another codex.
    const run = shell`set -o pipefail; curl -fsSL https://chatgpt.com/codex/install.sh | PATH="$HOME/.local/bin:$PATH" sh`;
    m.step("codex-install", { env, check: onPath("codex"), run });
  }
}
