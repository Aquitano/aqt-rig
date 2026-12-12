import { Context, Effect, Layer, ManagedRuntime, Schema } from "effect";
import {
  catalog,
  change,
  hubData,
  jobDetail,
  jobPage,
  sources,
  timeline,
  type BadgeChoice,
  type Submission,
} from "../../contract";
import { live } from "./mode";

export class HubError extends Schema.TaggedError<HubError>()("HubClient.HubError", {
  operation: Schema.String,
  message: Schema.String,
  status: Schema.optionalKey(Schema.Number),
}) {}

const fileText = Schema.Struct({ text: Schema.String });
const issued = Schema.Struct({ id: Schema.String, token: Schema.String });
const refusal = Schema.Struct({ error: Schema.String });

export type ClientKind = "worker" | "submitter";
type ClientRef = { id: string; kind: ClientKind };
export type JobQuery = { project?: string; section?: string; cursor?: string };
export type TimelineQuery = { cursor?: string; expectedVersion?: string };
export type Edit = { base: string; path: string; text: string };
export type FileText = typeof fileText.Type;
export type Issued = typeof issued.Type;

type Call = { operation: string; path: string; body?: unknown };
type Reply<A> = Effect.Effect<A, HubError>;

function query(values: Record<string, string | undefined>) {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(values)) if (value) search.set(key, value);
  const text = search.toString();
  return text ? `?${text}` : "";
}

const send = Effect.fnUntraced(function* ({ operation, path, body }: Call) {
  // The sample fleet is a file on disk. It has no hub to ask.
  if (!live) return yield* new HubError({ operation, message: "The sample fleet is disconnected" });
  const response = yield* Effect.tryPromise({
    try: (signal) =>
      fetch(`/api/${path}`, {
        signal,
        headers: { "X-Rig-Hub": "operator", "Content-Type": "application/json" },
        ...(body !== undefined && { method: "POST", body: JSON.stringify(body) }),
      }),
    catch: () => new HubError({ operation, message: "The hub cannot be reached" }),
  });
  if (response.ok) return response;
  const reason = yield* Effect.tryPromise(() => response.json()).pipe(
    Effect.flatMap(Schema.decodeUnknownEffect(refusal)),
    Effect.map((data) => data.error),
    Effect.orElseSucceed(() => `Hub returned ${response.status}`),
  );
  return yield* new HubError({ operation, message: reason, status: response.status });
});

const within = <A>(operation: string, effect: Reply<A>) =>
  effect.pipe(
    Effect.timeoutOrElse({
      duration: "30 seconds",
      orElse: () => Effect.fail(new HubError({ operation, message: "The hub did not answer in 30 seconds" })),
    }),
  );

const done = (call: Call) => within(call.operation, Effect.asVoid(send(call)));

const read = <S extends Schema.Codec<unknown, unknown>>(schema: S, call: Call): Reply<S["Type"]> =>
  within(
    call.operation,
    Effect.gen(function* () {
      const response = yield* send(call);
      const data = yield* Effect.tryPromise({
        try: (): Promise<unknown> => response.json(),
        catch: () => new HubError({ operation: call.operation, message: "The hub sent a reply that is not JSON" }),
      });
      return yield* Schema.decodeUnknownEffect(schema)(data).pipe(
        Effect.mapError(
          (error) =>
            new HubError({
              operation: call.operation,
              message: `The hub sent a reply this page cannot read: ${error.message.replace(/\s*\n\s*/g, " ").slice(0, 160)}`,
            }),
        ),
      );
    }),
  );

const id = encodeURIComponent;

const operations = {
  fleet: Effect.fn("HubClient.fleet")(() => read(hubData, { operation: "fleet", path: "fleet" })),
  sources: Effect.fn("HubClient.sources")(() => read(sources, { operation: "sources", path: "sources" })),
  job: Effect.fn("HubClient.job")((job: string) => read(jobDetail, { operation: "job", path: `jobs/${id(job)}` })),
  jobs: Effect.fn("HubClient.jobs")((input: JobQuery) =>
    read(jobPage, { operation: "jobs", path: `jobs${query(input)}` }),
  ),
  submit: Effect.fn("HubClient.submit")((input: Submission) =>
    read(jobDetail, { operation: "submit", path: "jobs", body: input }),
  ),
  cancel: Effect.fn("HubClient.cancel")((job: string) =>
    done({ operation: "cancel", path: `jobs/${id(job)}/cancel`, body: {} }),
  ),
  reserve: Effect.fn("HubClient.reserve")((input: { id: string; reserved: boolean }) =>
    done({ operation: "reserve", path: "reserve", body: input }),
  ),
  config: Effect.fn("HubClient.config")(() => read(catalog, { operation: "config", path: "config" })),
  configFile: Effect.fn("HubClient.configFile")((base: string, path: string) =>
    read(fileText, { operation: "configFile", path: `config/file${query({ path, base })}` }),
  ),
  proposeEdit: Effect.fn("HubClient.proposeEdit")((edit: Edit) =>
    read(change, { operation: "proposeEdit", path: "config/pr", body: edit }),
  ),
  timeline: Effect.fn("HubClient.timeline")((session: string, input: TimelineQuery) =>
    read(timeline, { operation: "timeline", path: `traces/${id(session)}/timeline${query(input)}` }),
  ),
  runPilot: Effect.fn("HubClient.runPilot")(() => done({ operation: "runPilot", path: "pilot", body: {} })),
  issueClient: Effect.fn("HubClient.issueClient")(
    (input: ClientRef & { badge?: BadgeChoice }) =>
      read(issued, { operation: "issueClient", path: "clients", body: input }),
  ),
  revoke: Effect.fn("HubClient.revoke")((input: ClientRef) =>
    done({ operation: "revoke", path: "revoke", body: input }),
  ),
  badge: Effect.fn("HubClient.badge")((machine: string, badge: BadgeChoice | null) =>
    done({ operation: "badge", path: "badge", body: { id: machine, badge } }),
  ),
};

export type Interface = typeof operations;

export class HubClient extends Context.Service<HubClient, Interface>()("@rig-hub/HubClient") {}

export const layer = Layer.succeed(HubClient, HubClient.of(operations));

const runtime = ManagedRuntime.make(layer);

function run<A>(use: (client: Interface) => Reply<A>, signal?: AbortSignal): Promise<A> {
  return runtime.runPromise(Effect.flatMap(HubClient, use), { signal });
}

// A change is sent once and never cancelled, so it takes the operation's own arguments and no signal.
const write =
  <Args extends readonly unknown[], A>(pick: (hub: Interface) => (...args: Args) => Reply<A>) =>
  (...args: Args) =>
    run((hub) => pick(hub)(...args));

export const requests = {
  fleet: (signal?: AbortSignal) => run((hub) => hub.fleet(), signal),
  sources: (signal?: AbortSignal) => run((hub) => hub.sources(), signal),
  job: (job: string, signal?: AbortSignal) => run((hub) => hub.job(job), signal),
  jobs: (input: JobQuery = {}, signal?: AbortSignal) => run((hub) => hub.jobs(input), signal),
  config: (signal?: AbortSignal) => run((hub) => hub.config(), signal),
  configFile: (base: string, path: string, signal?: AbortSignal) => run((hub) => hub.configFile(base, path), signal),
  timeline: (session: string, input: TimelineQuery = {}, signal?: AbortSignal) =>
    run((hub) => hub.timeline(session, input), signal),
  submit: write((hub) => hub.submit),
  cancel: write((hub) => hub.cancel),
  reserve: write((hub) => hub.reserve),
  proposeEdit: write((hub) => hub.proposeEdit),
  runPilot: write((hub) => hub.runPilot),
  issueClient: write((hub) => hub.issueClient),
  revoke: write((hub) => hub.revoke),
  badge: write((hub) => hub.badge),
};

export function message(error: unknown) {
  return error instanceof Error && error.message ? error.message : "The request failed";
}
