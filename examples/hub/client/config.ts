import { readFileSync } from "node:fs";
import { homedir } from "node:os";
import { dirname, resolve } from "node:path";
import { z } from "zod";
import { name } from "../contract.ts";

const connection = z.object({
  url: z.url().refine((value) => {
    const url = new URL(value);
    return (
      !url.username &&
      !url.password &&
      !url.search &&
      !url.hash &&
      url.pathname === "/" &&
      (url.protocol === "https:" ||
        (url.protocol === "http:" && ["localhost", "127.0.0.1", "[::1]"].includes(url.hostname)))
    );
  }, "Use a hub origin without a path. HTTPS is required outside localhost."),
  tokenFile: z.string().min(1),
});
const folder = z.string().min(1);
export const workerConfig = connection
  .extend({
    slots: z.int().min(1).max(64).default(1),
    reserveGiB: z.number().nonnegative().default(10),
    onBattery: z.boolean().default(false),
    volume: folder.optional(),
    configRepo: folder.optional(),
    turnstashId: z.uuid().optional(),
    agents: z.record(name, z.object({ instructions: folder, skills: folder })).default({}),
    projects: z
      .record(
        name,
        z.object({
          repo: folder,
          fetch: z.boolean().default(false),
          jobs: z.record(
            name,
            z.object({
              command: z.array(z.string().min(1)).min(1),
              timeout: z.int().min(1).max(86400).default(1200),
            }),
          ),
        }),
      )
      .default({}),
  })
  .strict();

export type WorkerConfig = z.infer<typeof workerConfig>;
export type Project = WorkerConfig["projects"][string];

export function readConfig(file: string) {
  const root = dirname(resolve(file));
  const path = (value: string) =>
    value.startsWith("~/") ? resolve(homedir(), value.slice(2)) : resolve(root, value);
  const config = workerConfig.parse(JSON.parse(readFileSync(file, "utf8")));
  config.tokenFile = path(config.tokenFile);
  if (config.volume) config.volume = path(config.volume);
  if (config.configRepo) config.configRepo = path(config.configRepo);
  for (const project of Object.values(config.projects)) project.repo = path(project.repo);
  for (const agent of Object.values(config.agents)) {
    agent.instructions = path(agent.instructions);
    agent.skills = path(agent.skills);
  }
  return config;
}

export function client(config: z.infer<typeof connection>) {
  const token = readFileSync(config.tokenFile, "utf8").split("\n")[0].trim();
  if (!token) throw new Error("The client token file is empty");
  return async (path: string, value?: unknown): Promise<unknown> => {
    const response = await fetch(new URL(path, config.url), {
      headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
      redirect: "error",
      signal: AbortSignal.timeout(10_000),
      ...(value !== undefined && { method: "POST", body: JSON.stringify(value) }),
    });
    if (!response.ok) {
      const result = z.object({ error: z.string() }).safeParse(await response.json().catch(() => null));
      throw new Error(`${path}: ${response.status} ${result.success ? result.data.error : response.statusText}`);
    }
    return response.status === 204 ? null : response.json();
  };
}
export type Client = ReturnType<typeof client>;
