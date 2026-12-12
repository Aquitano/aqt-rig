import type { Sources } from "../../contract";
import { lastHour } from "../../domain/fleet";
import { sampleMachines, waveform } from "../../domain/sample";
import { traffic } from "../../domain/traffic";

const units = (n: number) => ({
  requests: 240 * n,
  inputTokens: 78_000 * n,
  outputTokens: 22_000 * n,
  cacheReadTokens: 31_000 * n,
  cacheWriteTokens: 4000 * n,
  costUsd: 0.26 * n,
});

export function sampleSources(): Sources {
  const at = Date.now();
  const providers = ["OpenAI", "Anthropic", "Google", "Local"];
  const models = [
    [
      "gpt-6",
      "gpt-6-mini",
      "gpt-6-codex",
      "gpt-5.5",
      "gpt-5-mini",
      "gpt-5.4",
      "gpt-5.3-codex",
      "gpt-oss",
      "o4-mini",
      "o3",
      "o3-mini",
      "gpt-4.1",
    ],
    ["opus", "sonnet", "haiku", "opus-latest", "sonnet-latest", "haiku-latest", "opus-long", "sonnet-long"],
    [
      "gemini-pro",
      "gemini-flash",
      "gemini-flash-lite",
      "gemini-pro-latest",
      "gemini-flash-latest",
      "gemma",
      "gemma-3",
    ],
    ["qwen", "llama", "deepseek", "mistral", "codestral"],
  ].flatMap((ids, i) => ids.map((id) => ({ id, owned_by: providers[i] })));
  const mean = waveform(351);
  const delta = waveform(610);
  const timings = lastHour(at).map((time, i) => {
    const latency = Math.floor(mean[i] * 8 + 9);
    return { at: time, mean: latency, peak: latency + Math.floor(delta[i] * 5), checks: 2 };
  });
  const projects = ["aqt-rig", "aqt-turnstash", "aqt-review", "dotfiles"];
  const ids = ["gpt-6-codex", "opus", "gemini-pro", "qwen"];
  const byModel = [179, 132, 83, 18].map((n, i) => ({ ...units(n), modelId: ids[i], route: providers[i] }));
  const daily = waveform(5391, 14).map((n, i) => ({
    date: new Date(at - (13 - i) * 86_400_000).toISOString().slice(0, 10),
    ...units(i === 13 ? 412 : Math.round(100 + n * 350)),
  }));
  const byMachine = sampleMachines.map((m, i) => ({
    name: m.name,
    id: m.name,
    os: m.os,
    arch: m.arch,
    agentVersion: "0.8.0",
    conversations: [12, 9, 15, 2, 10][i],
    costUsd: [22.15, 17.45, 28.5, 6.32, 32.7][i],
    lastSeenAt: new Date(at - m.syncMinutes * 60_000).toISOString(),
  }));
  const sessions = waveform(282, 20).map((n, i) => ({
    provider: ["codex", "claude", "opencode", "pi"][i % 4],
    id: `local-${100 - i}`,
    projectKey: projects[Math.floor(n * 4)],
    machineIds: [byMachine[i % 5].id],
    gitBranch: i % 2 ? "main" : "feat/worker-pool",
    startedAt: new Date(at - (i + 1) * 1_200_000).toISOString(),
    endedAt: new Date(i < 2 ? at - 2000 : at - (i + 1) * 1_200_000 + n * 1_150_000).toISOString(),
    messageCount: Math.round(n * 80 + 4),
    requestCount: i < 2 ? [22, 34][i] : Math.round(n * 24 + 3),
    costUsd: n * 4.5,
  }));
  const calls = waveform(195, 600).map((n, i) => {
    const failed = i % 81 === 3;
    const slot = Math.min(3, Math.floor(n * 4));
    const ms = Math.round(350 + n * 1900 + mean[i % 60] * 1750);
    return {
      at: at - (i + 1) * 5980,
      model: ids[slot],
      provider: providers[slot],
      sessionId: slot < 2 && i < (slot === 0 ? 78 : 110) ? sessions[slot].id : undefined,
      alias: slot === 0 ? "primary" : undefined,
      ms,
      failed,
      first: !failed && i % 4 !== 0 ? Math.round(ms * 0.18) : undefined,
      code: failed ? (i % 2 ? 429 : 503) : undefined,
      input: failed ? 0 : Math.round(n * 7000),
      output: failed ? 0 : Math.round(n * 1200),
      cached: failed ? 0 : Math.round(n * 3200),
    };
  });
  return {
    traffic: traffic(calls, at, 0),
    router: { at, data: { models, timings, auth: true } },
    traces: { at, data: { sessions, url: "" } },
    turnstash: {
      at,
      data: {
        generatedAt: new Date(at).toISOString(),
        byModel,
        daily,
        byMachine,
        overall: { ...units(412), reasoningTokens: 840_000, unpricedRequests: 0, conversations: 48 },
        byProject: byModel.map((m, i) => ({
          projectKey: projects[i],
          costUsd: m.costUsd,
          requests: m.requests,
          conversations: [17, 12, 10, 9][i],
        })),
        subscriptions: [
          {
            provider: "codex",
            plans: ["Developer"],
            planCosts: [{ currency: "USD", amount: 6.45 }],
            apiUsd: byModel[0].costUsd,
          },
          {
            provider: "claude",
            plans: ["Max"],
            planCosts: [{ currency: "EUR", amount: 3.26 }],
            apiUsd: byModel[1].costUsd,
          },
        ],
      },
    },
  };
}
