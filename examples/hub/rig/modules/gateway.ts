import type { Machine } from "aqt-rig";

type ResponsesURL = `https://${string}/v1` | `http://${"localhost" | "127.0.0.1"}:${number}/v1`;

export function gateway(m: Machine, { url, model }: { url: ResponsesURL; model: string }) {
  m.toml("~/.codex/rig-hub.config.toml", {
    model,
    model_provider: "rig_hub",
    model_providers: {
      rig_hub: {
        name: "CLIProxyAPI",
        base_url: url,
        wire_api: "responses",
        env_key: "RIG_HUB_ROUTER_KEY",
      },
    },
  });
}
