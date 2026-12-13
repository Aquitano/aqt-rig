import { randomUUID } from "node:crypto";
import { Cause, Clock, Console, Deferred, Effect, Fiber, Schedule, Schema } from "effect";
import { assignment, heartbeat, workerReply, type Assignment, type Heartbeat } from "../contract/index.ts";
import { collect, observe } from "./collect.ts";
import { errorText, redeliver, request, type Client, type WorkerConfig } from "./config.ts";
import { head } from "./git.ts";
import { perform } from "./job.ts";

class ProbeError extends Schema.TaggedError<ProbeError>()("Worker.ProbeFailed", { message: Schema.String }) {}

const probe = <A>(read: () => Promise<A>) =>
  Effect.tryPromise({ try: read, catch: (cause) => new ProbeError({ message: errorText(cause) }) });

const decodeHeartbeat = Schema.decodeUnknownEffect(heartbeat);
const decodeClaim = Schema.decodeUnknownEffect(Schema.NullOr(assignment));

const report = (label: string) => (cause: Cause.Cause<{ readonly message: string }>) =>
  Console.error(`${label}: ${Cause.hasFails(cause) ? errorText(Cause.squash(cause)) : Cause.pretty(cause)}`);

function worker(config: WorkerConfig, api: Client, interval: number) {
  const active = new Map<string, { cancel: Deferred.Deferred<void>; fiber: Fiber.Fiber<void> }>();
  const started = new Set<string>();
  let lastSuccess = 0;
  let lastScan = 0;
  let scanned: Pick<Heartbeat, "offers" | "configHead"> | null = null;
  let requestId = randomUUID();
  let unsettled = false;

  const cancel = (id: string) => {
    const job = active.get(id);
    if (job) {
      Deferred.doneUnsafe(job.cancel, Effect.void);
    }
  };
  const cancelAll = () => {
    for (const id of active.keys()) {
      cancel(id);
    }
  };

  const scan = Effect.gen(function* () {
    const offers: Array<Heartbeat["offers"][number]> = [];
    for (const [project, { repo, fetch, jobs }] of Object.entries(config.projects)) {
      const revision = yield* probe(() => head(repo)).pipe(
        Effect.catch((error) => Console.error(`${project} not offered: ${error.message}`).pipe(Effect.as(null))),
      );
      if (!revision) {
        continue;
      }
      for (const [task, { timeout }] of Object.entries(jobs)) {
        offers.push({ project, task, timeout, head: revision, fetch });
      }
    }
    const { configRepo } = config;
    const configHead = configRepo
      ? yield* probe(() => head(configRepo)).pipe(
          Effect.catch((error) => Console.error(`Config: ${error.message}`).pipe(Effect.as(null))),
        )
      : undefined;
    const inventory = yield* probe(() => observe(config.agents)).pipe(
      Effect.map((inventory) => ({ inventory })),
      Effect.catch((error) =>
        Console.error(`Inventory: ${error.message}`).pipe(
          Effect.as({ inventoryError: "Could not read agent files. Check the worker log and directory permissions." }),
        ),
      ),
    );
    return { offers, ...(configHead !== undefined && { configHead }), ...inventory };
  });

  const start = (job: Assignment) =>
    Effect.gen(function* () {
      if (started.has(job.id)) {
        return yield* Console.error(`Job ${job.id}: assigned twice, not run again`);
      }
      started.add(job.id);
      if (started.size > 1024) {
        started.delete(started.values().next().value ?? job.id);
      }
      const stop = Deferred.makeUnsafe<void>();
      const fiber = yield* perform(config, api, job, stop).pipe(
        Effect.catchCause(report(`Job ${job.id}`)),
        Effect.ensuring(Effect.sync(() => active.delete(job.id))),
        Effect.forkDetach,
      );
      active.set(job.id, { cancel: stop, fiber });
    });

  // The hub answers a repeated requestId with the same assignment until the worker acknowledges it,
  // and with nothing once that job ended. So the id changes only once a reply has been read, and then
  // always, or an empty reply would repeat for good. Shutdown waits for the reply for the same reason.
  const claim = Effect.gen(function* () {
    unsettled = true;
    const reply = yield* request(api, "/api/worker/claim", Schema.Unknown, { requestId }).pipe(
      Effect.retry(redeliver(2)),
    );
    unsettled = false;
    requestId = randomUUID();
    const job = yield* decodeClaim(reply);
    if (!job) {
      return false;
    }
    yield* start(job);
    return true;
  }).pipe(Effect.uninterruptible);

  const pass = Effect.gen(function* () {
    const fresh = !scanned || (yield* Clock.currentTimeMillis) - lastScan > 60_000 ? yield* scan : null;
    const info = yield* decodeHeartbeat({
      slots: config.slots,
      reserve: config.reserveGiB,
      onBattery: config.onBattery,
      ...(fresh ?? scanned),
      sample: yield* probe(() => collect(config)),
      ...(config.turnstashId && { turnstashId: config.turnstashId }),
      active: [...active.keys()],
    });
    const reply = yield* request(api, "/api/worker/heartbeat", workerReply, info);
    lastSuccess = yield* Clock.currentTimeMillis;
    if (fresh) {
      lastScan = lastSuccess;
      scanned = { offers: info.offers, ...(info.configHead !== undefined && { configHead: info.configHead }) };
    }
    reply.cancel.forEach(cancel);
    while ((unsettled || (!reply.reserved && info.offers.length > 0)) && active.size < config.slots) {
      if (!(yield* claim)) {
        break;
      }
    }
  });

  const watchdog = Effect.gen(function* () {
    if ((yield* Clock.currentTimeMillis) - lastSuccess > 70_000) {
      cancelAll();
    }
  });

  return Effect.gen(function* () {
    lastSuccess = yield* Clock.currentTimeMillis;
    yield* Effect.forkChild(watchdog.pipe(Effect.repeat(Schedule.spaced("5 seconds"))));
    yield* pass.pipe(
      Effect.catchCauseIf((cause) => !Cause.hasInterrupts(cause), report("Worker")),
      Effect.repeat(Schedule.spaced(interval)),
    );
  }).pipe(
    Effect.ensuring(
      Effect.suspend(() => {
        cancelAll();
        return Fiber.awaitAll([...active.values()].map((job) => job.fiber));
      }),
    ),
  );
}

/** Returns the stop function: it cancels running jobs and resolves once their results are reported. */
export function startWorker(config: WorkerConfig, api: Client, interval = 5000) {
  const fiber = Effect.runFork(worker(config, api, interval));
  return () => Effect.runPromise(Fiber.interrupt(fiber));
}
