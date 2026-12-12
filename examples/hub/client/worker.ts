import { execFile, spawn } from "node:child_process";
import { accessSync, constants } from "node:fs";
import { delimiter, join } from "node:path";
import { setTimeout as pause } from "node:timers/promises";
import { z } from "zod";
import {
  assignment,
  heartbeat,
  maxLog,
  workerReply,
  type Assignment,
  type Completion,
  type Heartbeat,
} from "../contract.ts";
import { collect, observe } from "./collect.ts";
import { head, inWorktree } from "./git.ts";
import type { Client, WorkerConfig } from "./config.ts";

const errorText = (error: unknown) => (error instanceof Error ? error.message : String(error));

function queued(command: string[]) {
  if (command[0] === "q") return command;
  for (const dir of (process.env.PATH ?? "").split(delimiter)) {
    if (!dir) continue;
    const q = join(dir, process.platform === "win32" ? "q.exe" : "q");
    try {
      accessSync(q, constants.X_OK);
      return [q, ...command];
    } catch {
      continue;
    }
  }
  return command;
}

function execute(cwd: string, command: string[], signal: AbortSignal, log: (data: string) => void) {
  signal.throwIfAborted();
  const windows = process.platform === "win32";
  const [bin, ...args] = queued(command);
  const allow =
    /^(PATH|HOME|USER|LANG|SHELL|TMP|TEMP|TMPDIR|USERPROFILE|APPDATA|LOCALAPPDATA|SYSTEMROOT|COMSPEC|PATHEXT|PROGRAMFILES|WINDIR|HOMEDRIVE|HOMEPATH)$/i;
  const env = Object.fromEntries(Object.entries(process.env).filter(([key]) => allow.test(key)));
  return new Promise<number>((resolve, reject) => {
    const child = spawn(bin, args, {
      cwd,
      env: { ...env, CI: "true", Q_TIMEOUT: "600", GIT_TERMINAL_PROMPT: "0" },
      stdio: ["ignore", "pipe", "pipe"],
      detached: !windows,
      windowsHide: true,
    });
    const abort = () => {
      if (!child.pid) return;
      if (windows) execFile("taskkill", ["/PID", String(child.pid), "/T", "/F"], { windowsHide: true });
      else {
        try {
          process.kill(-child.pid, "SIGKILL");
        } catch {
          child.kill("SIGKILL");
        }
      }
    };
    signal.addEventListener("abort", abort, { once: true });
    child.stdout.setEncoding("utf8").on("data", log);
    child.stderr.setEncoding("utf8").on("data", log);
    child.once("error", reject);
    child.once("close", (code) => {
      signal.removeEventListener("abort", abort);
      resolve(code ?? -1);
    });
  });
}

async function deliver(send: () => Promise<unknown>) {
  for (let attempt = 0; ; attempt++) {
    try {
      await send();
      return;
    } catch (error) {
      if (attempt === 4) throw error;
      await pause(250 * 2 ** attempt);
    }
  }
}

export async function perform(config: WorkerConfig, api: Client, job: Assignment, controller: AbortController) {
  const project = config.projects[job.project];
  const recipe = project?.jobs?.[job.task];
  if (!recipe?.command) throw new Error("Job is not configured on this worker");
  const path = `/api/worker/${job.id}`;
  const deadline = AbortSignal.timeout(recipe.timeout * 1000);
  const signal = AbortSignal.any([controller.signal, deadline]);
  let pending = "";
  let part = "";
  let sequence = 1;
  let sending = false;
  function log(data: string) {
    pending = (pending + data.replaceAll("\0", "")).slice(-maxLog);
  }
  async function flush(publishing = false) {
    if (sending || (!part && !pending && !publishing)) return;
    sending = true;
    if (!part) {
      part = pending.slice(0, 60_000);
      pending = pending.slice(part.length);
    }
    try {
      const result = await api(`${path}/output`, { log: part, publishing, sequence });
      if (z.object({ cancel: z.boolean() }).parse(result).cancel) controller.abort();
      part = "";
      sequence++;
    } finally {
      sending = false;
    }
  }
  let inFlight: Promise<void> = Promise.resolve();
  const timer = setInterval(() => {
    if (!sending) inFlight = flush().catch((error) => console.error(errorText(error)));
  }, 400);
  let result: Completion;
  try {
    const exitCode = await inWorktree(project, job, signal, async (cwd) => {
      log(`${job.project} · ${job.task} · ${job.commit.slice(0, 10)}\n`);
      const code = await execute(cwd, recipe.command, signal, log);
      signal.throwIfAborted();
      return code;
    });
    result = { exitCode, state: exitCode === 0 ? "succeeded" : "failed", error: null };
  } catch (error) {
    const state = deadline.aborted ? "timed-out" : controller.signal.aborted ? "cancelled" : "failed";
    result = { state, exitCode: -1, error: errorText(error).slice(0, 4096) };
  } finally {
    clearInterval(timer);
  }
  await inFlight;
  do {
    await deliver(() => flush(true));
  } while (pending);
  await deliver(() => api(`${path}/finish`, result));
}

export function startWorker(config: WorkerConfig, api: Client, interval = 5000) {
  const active = new Map<string, { controller: AbortController; done: Promise<void> }>();
  let lastSuccess = Date.now();
  let lastScan = 0;
  let previous: Heartbeat | null = null;
  let stopped = false;
  let timer: NodeJS.Timeout;
  let pending: Promise<void>;
  async function poll() {
    try {
      const scan = !previous || Date.now() - lastScan > 60_000;
      const offers: Heartbeat["offers"] = [];
      if (scan) {
        for (const [name, project] of Object.entries(config.projects)) {
          try {
            const revision = await head(project.repo);
            for (const [task, job] of Object.entries(project.jobs)) {
              offers.push({ project: name, task, timeout: job.timeout, head: revision, fetch: project.fetch });
            }
          } catch (error) {
            console.error(`${name} not offered: ${errorText(error)}`);
          }
        }
      }
      const configHead =
        scan && config.configRepo
          ? await head(config.configRepo).catch((error) => {
              console.error(`Config: ${errorText(error)}`);
              return null;
            })
          : previous?.configHead;
      const inventory = scan
        ? await observe(config.agents)
            .then((inventory) => ({ inventory }))
            .catch((error) => {
              console.error(`Inventory: ${errorText(error)}`);
              return {
                inventoryError: "Could not read agent files. Check the worker log and directory permissions.",
              };
            })
        : {};
      const info: Heartbeat = heartbeat.parse({
        slots: config.slots,
        reserve: config.reserveGiB,
        onBattery: config.onBattery,
        offers: scan ? offers : previous?.offers,
        sample: await collect(config),
        ...inventory,
        configHead,
        turnstashId: config.turnstashId,
        active: [...active.keys()],
      });
      const reply = workerReply.parse(await api("/api/worker/heartbeat", info));
      previous = info;
      lastSuccess = Date.now();
      if (scan) lastScan = lastSuccess;
      for (const id of reply.cancel) active.get(id)?.controller.abort();
      if (reply.reserved || !info.offers.length) return;
      for (let i = active.size; !stopped && i < config.slots; i++) {
        const job = assignment.nullable().parse(await api("/api/worker/claim", {}));
        if (!job) break;
        const controller = new AbortController();
        const done = perform(config, api, job, controller)
          .catch((error) => console.error(`Job ${job.id}: ${errorText(error)}`))
          .finally(() => active.delete(job.id));
        active.set(job.id, { controller, done });
        if (stopped) controller.abort();
      }
    } catch (error) {
      console.error(`Worker: ${errorText(error)}`);
    } finally {
      if (!stopped)
        timer = setTimeout(() => {
          pending = poll();
        }, interval);
    }
  }
  const watch = setInterval(() => {
    if (Date.now() - lastSuccess > 70_000) {
      for (const { controller } of active.values()) controller.abort();
    }
  }, 5000);
  pending = poll();
  return async () => {
    stopped = true;
    clearTimeout(timer);
    clearInterval(watch);
    for (const { controller } of active.values()) controller.abort();
    await pending;
    await Promise.all([...active.values()].map((item) => item.done));
  };
}
