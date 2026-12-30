import { Data, Effect, Schema } from "effect";
import {
  agentHosts,
  type approval,
  catalog,
  change,
  hostDetail,
  hubData,
  jobDetail,
  jobPage,
  jobTrace,
  sources,
  timeline,
  type AgentHosts,
  type badgeChange,
  type BadgeChoice,
  type ClientRef,
  type Edit,
  type jobQuery,
  type linkJob,
  type Registration,
  type reservation,
  type Sources,
  type Submission,
  type timelineQuery,
} from "../../contract";

export class HubError extends Data.TaggedError("HubClient.HubError")<{
  readonly operation: string;
  readonly message: string;
  readonly status?: number;
}> {}

const fileText = Schema.Struct({ text: Schema.String });
const issued = Schema.Struct({ id: Schema.String, token: Schema.String });
const refusal = Schema.Struct({ error: Schema.String });

type Codec = Schema.Codec<unknown, unknown>;

function query(values: Record<string, string | undefined>) {
  const set = Object.entries(values).flatMap(([key, value]) => (value ? [[key, value]] : []));
  const text = new URLSearchParams(set).toString();
  return text ? `?${text}` : "";
}

/** A reply and the ETag it came with, which the next request sends back. */
export type Tagged<A> = { tag: string | null; data: A };

const send = Effect.fnUntraced(function* (
  operation: string,
  path: string,
  body?: unknown,
  headers: Record<string, string> = {},
  method: "POST" | "PUT" = "POST",
) {
  const response = yield* Effect.tryPromise({
    try: (signal) =>
      fetch(`/api/${path}`, {
        signal,
        headers: { "X-Rig-Hub": "operator", "Content-Type": "application/json", ...headers },
        ...(body !== undefined && { method, body: JSON.stringify(body) }),
      }),
    catch: () => new HubError({ operation, message: "The hub cannot be reached" }),
  });
  if (response.ok || response.status === 304) {
    return response;
  }
  const reason = yield* Effect.tryPromise(() => response.json()).pipe(
    Effect.flatMap(Schema.decodeUnknownEffect(refusal)),
    Effect.map((data) => data.error),
    Effect.orElseSucceed(() => `Hub returned ${response.status}`),
  );
  return yield* new HubError({ operation, message: reason, status: response.status });
});

const decode = <S extends Codec>(operation: string, schema: S) =>
  Effect.fnUntraced(function* (response: Response) {
    const data = yield* Effect.tryPromise({
      try: () => response.json(),
      catch: () => new HubError({ operation, message: "The hub sent a reply that is not JSON" }),
    });
    return yield* Schema.decodeUnknownEffect(schema)(data).pipe(
      Effect.mapError(({ message }) => {
        const reason = message.replaceAll(/\s*\n\s*/g, " ").slice(0, 160);
        return new HubError({ operation, message: `The hub sent a reply this page cannot read: ${reason}` });
      }),
    );
  });

// The one place a request leaves Effect: TanStack Query takes a Promise, and its signal interrupts the request.
const run = <A>(operation: string, reply: Effect.Effect<A, HubError>, signal?: AbortSignal) =>
  Effect.runPromise(
    reply.pipe(
      Effect.timeoutOrElse({
        duration: "30 seconds",
        orElse: () => Effect.fail(new HubError({ operation, message: "The hub did not answer in 30 seconds" })),
      }),
      Effect.withSpan(`HubClient.${operation}`),
    ),
    { signal },
  );

// A read takes the signal of the query that asks. A change is sent once and never cancelled, so it takes none.
const get = <S extends Codec>(operation: string, path: string, schema: S, signal?: AbortSignal): Promise<S["Type"]> =>
  run(operation, Effect.flatMap(send(operation, path), decode(operation, schema)), signal);

function post(operation: string, path: string, body: unknown): Promise<void>;
function post<S extends Codec>(operation: string, path: string, body: unknown, schema: S): Promise<S["Type"]>;
function post(operation: string, path: string, body: unknown, schema?: Codec) {
  const sent = send(operation, path, body);
  return run(operation, schema ? Effect.flatMap(sent, decode(operation, schema)) : Effect.asVoid(sent));
}

const id = encodeURIComponent;
const tracePath = (job: string) => `jobs/${id(job)}/trace`;

// The hub answers 304 without a body when the tag still matches, so the reply held before stays.
const tagged = <S extends Codec>(
  operation: string,
  path: string,
  schema: S,
  previous?: Tagged<S["Type"]>,
  signal?: AbortSignal,
): Promise<Tagged<S["Type"]>> =>
  run(
    operation,
    Effect.gen(function* () {
      const response = yield* send(operation, path, undefined, previous?.tag ? { "If-None-Match": previous.tag } : {});
      if (previous && response.status === 304) {
        return previous;
      }
      const data = yield* decode(operation, schema)(response);
      return { tag: response.headers.get("ETag"), data };
    }),
    signal,
  );

export const requests = {
  fleet: (signal?: AbortSignal) => get("fleet", "fleet", hubData, signal),
  sources: (previous?: Tagged<Sources>, signal?: AbortSignal) => tagged("sources", "sources", sources, previous, signal),
  host: (machine: string, signal?: AbortSignal) => get("host", `hosts/${id(machine)}`, hostDetail, signal),
  agents: (previous?: Tagged<AgentHosts>, signal?: AbortSignal) => tagged("agents", "agents", agentHosts, previous, signal),
  job: (job: string, after?: number, signal?: AbortSignal) =>
    get("job", `jobs/${id(job)}${query({ after: after?.toString() })}`, jobDetail, signal),
  jobTrace: (job: string, signal?: AbortSignal) => get("jobTrace", tracePath(job), jobTrace, signal),
  linkJob: (job: string, body: typeof linkJob.Type) =>
    run("linkJob", Effect.asVoid(send("linkJob", tracePath(job), body, {}, "PUT"))),
  jobs: (input: typeof jobQuery.Encoded = {}, signal?: AbortSignal) =>
    get("jobs", `jobs${query(input)}`, jobPage, signal),
  config: (signal?: AbortSignal) => get("config", "config", catalog, signal),
  configFile: (base: string, path: string, signal?: AbortSignal) =>
    get("configFile", `config/file${query({ path, base })}`, fileText, signal),
  timeline: (session: string, input: Omit<typeof timelineQuery.Encoded, "id"> = {}, signal?: AbortSignal) =>
    get("timeline", `traces/${id(session)}/timeline${query(input)}`, timeline, signal),
  submit: (input: Submission) => post("submit", "jobs", input, jobDetail),
  cancel: (job: string) => post("cancel", `jobs/${id(job)}/cancel`, {}),
  reserve: (input: typeof reservation.Type) => post("reserve", "reserve", input),
  approve: (input: typeof approval.Type) => post("approve", "approve", input),
  proposeEdit: (input: Edit) => post("proposeEdit", "config/pr", input, change),
  runPilot: () => post("runPilot", "pilot", {}),
  issueClient: (input: Registration) => post("issueClient", "clients", input, issued),
  revoke: (input: ClientRef) => post("revoke", "revoke", input),
  badge: (machine: string, badge: BadgeChoice | null) =>
    post("badge", "badge", { id: machine, badge } satisfies typeof badgeChange.Type),
};

export function message(error: unknown) {
  return error instanceof Error && error.message ? error.message : "The request failed";
}
