// Compares worker programs on this machine against a Hub in this process. It takes about a minute.
//
//   go build -trimpath -ldflags "-s -w" -o /tmp/argus-worker-go ./cmd/argus-worker
//   cargo build --release -p argus-worker
//   node scripts/bench-worker.ts go=/tmp/argus-worker-go rust=target/release/argus-worker
//
// Memory and CPU time come from /proc, so they are only measured on Linux.
import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { cpus, tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";

const ROUNDS = 5;
const STARTS = 4;
const JOBS = 10;
const IDLE_SECONDS = 20;
const TICKS_PER_SECOND = 100;

type Hub = { server: Server; url: string; beats: number; onBeat: () => void; assign?: (job: unknown) => void; onFinish: (body: Finish) => void };
type Finish = { state: string; error: string | null };
type Result = { name: string; megabytes: number; startMs: number; jobMs: number; slowestJobMs: number; rssMiB: number | null; peakMiB: number | null; cpuMsPerMinute: number | null };

async function startHub(): Promise<Hub> {
  const hub: Hub = { server: createServer(), url: "", beats: 0, onBeat: () => {}, onFinish: () => {} };
  hub.server.on("request", async (request, response) => {
    const chunks: Array<Buffer> = [];
    try {
      for await (const chunk of request) chunks.push(chunk);
    } catch (error) {
      // Stopping on the first heartbeat can interrupt the next claim.
      if (request.destroyed && (error as NodeJS.ErrnoException).code === "ECONNRESET") return;
      throw error;
    }
    const answer = (body: unknown) => response.setHeader("content-type", "application/json").end(JSON.stringify(body));
    const route = request.url?.split("/").at(-1);
    if (route === "heartbeat") {
      hub.beats++;
      hub.onBeat();
      const { inventoryDigest } = JSON.parse(Buffer.concat(chunks).toString());
      answer({ cancel: [], reserved: false, queued: false, claimWait: 20, inventoryDigest });
    } else if (route === "claim") {
      const { wait = 0 } = JSON.parse(Buffer.concat(chunks).toString());
      const assign = (job: unknown) => {
        clearTimeout(timer);
        if (hub.assign === assign) hub.assign = undefined;
        answer(job);
      };
      const timer = setTimeout(assign, wait * 1000, null);
      hub.assign = assign;
      response.once("close", () => {
        clearTimeout(timer);
        if (hub.assign === assign) hub.assign = undefined;
      });
    } else if (route === "finish") {
      answer({});
      hub.onFinish(JSON.parse(Buffer.concat(chunks).toString()));
    } else {
      answer({ cancel: false });
    }
  });
  await new Promise<void>((done) => hub.server.listen(0, "127.0.0.1", done));
  hub.url = `http://127.0.0.1:${(hub.server.address() as AddressInfo).port}`;
  return hub;
}

function median(values: Array<number>): number {
  const sorted = values.toSorted((a, b) => a - b);
  const middle = Math.floor(sorted.length / 2);
  return sorted.length % 2 ? sorted[middle] : (sorted[middle - 1] + sorted[middle]) / 2;
}

async function stop(worker: ChildProcess): Promise<void> {
  const gone = new Promise((done) => worker.once("close", done));
  worker.kill();
  await gone;
}

function usage(pid: number): { rss: number; peak: number; ticks: number } | null {
  if (!existsSync(`/proc/${pid}/status`)) return null;
  const status = readFileSync(`/proc/${pid}/status`, "utf8");
  const kib = (key: string) => Number(status.match(new RegExp(`^${key}:\\s+(\\d+)`, "m"))?.[1]);
  const stat = readFileSync(`/proc/${pid}/stat`, "utf8");
  const fields = stat.slice(stat.lastIndexOf(")") + 2).split(" ");
  return { rss: kib("VmRSS"), peak: kib("VmHWM"), ticks: Number(fields[11]) + Number(fields[12]) };
}

class Bench {
  readonly starts: Array<number> = [];
  readonly jobs: Array<number> = [];
  private readonly home = mkdtempSync(join(tmpdir(), "bench-worker-"));
  private readonly config = join(this.home, "worker.json");
  private readonly commit: string;
  private readonly name: string;
  private readonly program: string;
  private readonly hub: Hub;

  private constructor(name: string, program: string, hub: Hub) {
    [this.name, this.program, this.hub] = [name, program, hub];
    const git = (...args: Array<string>) => execFileSync("git", ["-c", "user.name=bench", "-c", "user.email=bench@example.org", "-c", "commit.gpgSign=false", ...args], { cwd: this.home, encoding: "utf8" }).trim();
    git("init", "-q");
    git("commit", "-q", "--allow-empty", "-m", "base");
    this.commit = git("rev-parse", "HEAD");
    writeFileSync(join(this.home, "token"), "bench");
    const jobs = { nothing: { command: ["git", "--version"] } };
    writeFileSync(this.config, JSON.stringify({ url: hub.url, tokenFile: "token", reserveGiB: 0, onBattery: true, projects: { bench: { repo: ".", jobs } } }));
  }

  static async of(name: string, program: string): Promise<Bench> {
    return new Bench(name, program, await startHub());
  }

  private start(): ChildProcess {
    return spawn(this.program, ["--config", this.config, "run"], { stdio: "ignore", env: { ...process.env, HOME: this.home } });
  }

  async round(): Promise<void> {
    for (let n = 0; n < STARTS; n++) {
      const began = performance.now();
      const beat = new Promise<void>((done) => (this.hub.onBeat = done));
      const worker = this.start();
      await beat;
      this.starts.push(performance.now() - began);
      await stop(worker);
    }
    this.hub.assign = undefined;
    const worker = this.start();
    for (let n = 0; n < JOBS; n++) this.jobs.push(await this.runJob());
    await stop(worker);
  }

  private async runJob(): Promise<number> {
    while (!this.hub.assign) await sleep(1);
    const finished = new Promise<Finish>((done) => (this.hub.onFinish = done));
    const began = performance.now();
    this.hub.assign({ id: crypto.randomUUID(), project: "bench", task: "nothing", commit: this.commit, patch: "" });
    const { state, error } = await finished;
    if (state !== "succeeded") throw new Error(`${this.name}: a job ${state}: ${error}`);
    return performance.now() - began;
  }

  async idle(): Promise<Result> {
    this.hub.assign = undefined;
    const worker = this.start();
    await this.runJob();
    const before = usage(worker.pid!);
    await sleep(IDLE_SECONDS * 1000);
    const after = usage(worker.pid!);
    await stop(worker);
    const isMeasured = before && after;
    return {
      name: this.name,
      megabytes: statSync(this.program).size / 1e6,
      startMs: median(this.starts),
      jobMs: median(this.jobs),
      slowestJobMs: Math.max(...this.jobs),
      rssMiB: isMeasured && after.rss / 1024,
      peakMiB: isMeasured && after.peak / 1024,
      cpuMsPerMinute: isMeasured && ((after.ticks - before.ticks) / TICKS_PER_SECOND / IDLE_SECONDS) * 60_000,
    };
  }

  end(): void {
    this.hub.server.closeAllConnections();
    this.hub.server.close();
    rmSync(this.home, { recursive: true, force: true });
  }
}

const programs = process.argv.slice(2).map((arg) => arg.split("=", 2));
if (programs.length === 0 || programs.some(([, path]) => !path)) {
  console.error("Usage: node scripts/bench-worker.ts <name>=<program>...");
  process.exit(2);
}
const benches = await Promise.all(programs.map(([name, path]) => Bench.of(name, resolve(path))));
let results: Array<Result>;
try {
  // They take turns, in another order each time, so what else the machine does slows down all of them.
  for (let n = 0; n < ROUNDS; n++) {
    for (const bench of n % 2 ? benches.toReversed() : benches) await bench.round();
  }
  results = await Promise.all(benches.map((bench) => bench.idle()));
} finally {
  for (const bench of benches) bench.end();
}
const rounded = results.map(({ name, ...numbers }) => [name, Object.fromEntries(Object.entries(numbers).map(([key, value]) => [key, value === null ? null : Number(value.toFixed(1))]))]);
console.log(`${cpus()[0]?.model}, ${process.platform}: medians of ${ROUNDS * STARTS} starts and ${ROUNDS * JOBS} jobs that run git --version, then ${IDLE_SECONDS} s idle; CPU time comes in steps of ${60_000 / TICKS_PER_SECOND / IDLE_SECONDS} ms a minute`);
console.table(Object.fromEntries(rounded));
