import { randomUUID } from "node:crypto";
import { Cache, Duration, Effect, Exit, Schema } from "effect";
import { HTTPException } from "hono/http-exception";
import { change, commit, type Catalog, type Change, type Host, type RepoFile } from "../contract/index.ts";
import { provider, runtime, type ProviderError, type Transport } from "./provider.ts";
import type { Settings } from "./sources.ts";
import type { Store } from "./store.ts";

export type { Catalog, Change, RepoFile };

const maxText = 256 * 1024;
export const edit = Schema.Struct({
  base: commit,
  path: Schema.String.check(Schema.isMinLength(1), Schema.isMaxLength(512)),
  text: Schema.String.check(Schema.isMinLength(1), Schema.isMaxLength(maxText)),
});

const reference = Schema.Struct({ sha: commit });
const tip = Schema.Struct({ sha: commit, commit: Schema.Struct({ tree: reference }) });
const tree = Schema.Struct({
  truncated: Schema.Boolean,
  tree: Schema.Array(
    Schema.Struct({ path: Schema.String, type: Schema.String, mode: Schema.String, sha: commit }),
  ),
});
const blob = Schema.Struct({ content: Schema.String, encoding: Schema.Literal("base64") });
const pull = Schema.Struct({
  number: Schema.Int,
  html_url: Schema.String.check(
    Schema.makeFilter((value) => (URL.canParse(value) && new URL(value).protocol === "https:") || "Use an HTTPS URL"),
  ),
  state: Schema.Literals(["open", "closed"]),
  merged_at: Schema.NullOr(Schema.String),
  merge_commit_sha: Schema.NullOr(commit),
});
const comparison = Schema.Struct({ status: Schema.String });
const stored = Schema.fromJsonString(change);
const isCommit = Schema.is(commit);

class ConfigError extends Schema.TaggedError<ConfigError>()("GitHub.ConfigError", {
  status: Schema.Literals([404, 409, 422, 502]),
  message: Schema.String,
}) {}

const conflict = "The config changed since you opened this file. Reload and review the new diff.";

function response(error: ConfigError | ProviderError) {
  switch (error._tag) {
    case "GitHub.ConfigError":
      return new HTTPException(error.status, { message: error.message });
    case "Provider.Rejected":
      return new HTTPException(502, { message: `GitHub returned ${error.status} for ${error.path}` });
    case "Provider.Malformed":
      return new HTTPException(502, { message: "GitHub returned an unexpected response" });
    case "Provider.Unreachable":
      return new HTTPException(502, { message: "GitHub did not respond. Try again." });
    case "Provider.CredentialUnavailable":
      return new HTTPException(500, { message: "The GitHub token file is missing or empty" });
  }
}

function allowed(path: string) {
  return (
    [
      "common/agents/AGENTS.md",
      "modules/agents.ts",
      "modules/fleet.ts",
      "modules/forge.ts",
      "modules/turnstash.ts",
      "modules/gateway.ts",
      "machines.yaml",
      "common/agents/skill-profiles.json",
      "common/agents/SKILLS.md",
      "common/agents/opencode.json",
      "common/agents/claude/settings.json.template",
    ].includes(path) ||
    /^common\/agents\/agent\/[\w-][\w.-]*\.md$/.test(path) ||
    /^common\/agents\/skills\/[\w-][\w.-]*\/SKILL\.md$/.test(path)
  );
}

// Git objects never change, so a successful lookup stays for good and a failed one is asked again.
const immutable = <A, E>(exit: Exit.Exit<A, E>) => (Exit.isSuccess(exit) ? Duration.infinity : Duration.zero);

export function github(store: Store, config: NonNullable<Settings["github"]>, baseUrl = "https://api.github.com") {
  const { db } = store;
  const { repo, branch } = config;
  const api = provider({
    base: `${baseUrl}/repos/${repo}`,
    tokenFile: config.tokenFile,
    timeout: "12 seconds",
    accept: "application/vnd.github+json",
    retryReads: true,
  });
  const save = db.prepare("INSERT OR REPLACE INTO changes(repo, number, body) VALUES(?,?,?)");
  const latest = db.prepare("SELECT body FROM changes WHERE repo=? ORDER BY number DESC LIMIT 10");

  const caches = Effect.all({
    files: Cache.makeWith(
      Effect.fn("GitHub.files")(function* (sha: string) {
        const entries = yield* api.get(`/git/trees/${sha}`, tree, { recursive: "1" });
        if (entries.truncated)
          return yield* new ConfigError({ status: 502, message: "GitHub returned an incomplete config tree" });
        return entries.tree
          .filter((f) => f.type === "blob" && f.mode === "100644" && allowed(f.path))
          .map(({ path, sha }): RepoFile => ({ path, sha }));
      }),
      { capacity: 4, timeToLive: immutable },
    ),
    texts: Cache.makeWith(
      Effect.fn("GitHub.text")(function* (sha: string) {
        const data = yield* api.get(`/git/blobs/${sha}`, blob);
        const text = Buffer.from(data.content, "base64").toString("utf8");
        if (text.length > maxText || text.includes("\0"))
          return yield* new ConfigError({ status: 422, message: "Choose a text file up to 256 KiB" });
        return text;
      }),
      { capacity: 16, timeToLive: immutable },
    ),
    descendants: Cache.makeWith(
      Effect.fn("GitHub.descends")(function* (range: string) {
        const { status } = yield* api.get(`/compare/${range}`, comparison, { per_page: "1" });
        return status === "ahead" || status === "identical";
      }),
      { capacity: 1024, timeToLive: immutable },
    ),
  });
  const { files, texts, descendants } = runtime.runSync(caches);

  const load = Effect.fn("GitHub.load")(function* () {
    const head = yield* api.get(`/commits/${encodeURIComponent(branch)}`, tip);
    const tree = head.commit.tree.sha;
    return { base: head.sha, tree, files: yield* Cache.get(files, tree) };
  });

  const file = Effect.fn("GitHub.file")(function* (base: string, path: string) {
    const current = yield* load();
    if (current.base !== base) return yield* new ConfigError({ status: 409, message: conflict });
    const item = current.files.find((f) => f.path === path);
    if (!item) return yield* new ConfigError({ status: 404, message: "Unknown config file" });
    return { text: yield* Cache.get(texts, item.sha), tree: current.tree };
  });

  const remember = (path: string, ref: string, response: typeof pull.Type) =>
    Effect.sync(() => {
      const change: Change = {
        number: response.number,
        url: response.html_url,
        path,
        branch: ref,
        state: response.merged_at ? "merged" : response.state,
        merge: response.merged_at ? response.merge_commit_sha : null,
      };
      save.run(repo, change.number, JSON.stringify(change));
      return change;
    });

  const submit = Effect.fn("GitHub.propose")(function* (input: typeof edit.Type) {
    const current = yield* file(input.base, input.path);
    if (current.text === input.text)
      return yield* new ConfigError({ status: 422, message: "The file has no changes" });
    const title = `feat(agents): update ${input.path}`;
    const next = yield* api.post(
      "/git/trees",
      {
        base_tree: current.tree,
        tree: [{ path: input.path, mode: "100644", type: "blob", content: input.text }],
      },
      reference,
    );
    const revision = yield* api.post(
      "/git/commits",
      { message: title, tree: next.sha, parents: [input.base] },
      reference,
    );
    const ref = `rig/agents-${randomUUID().slice(0, 12)}`;
    yield* api.post("/git/refs", { ref: `refs/heads/${ref}`, sha: revision.sha }, Schema.Unknown);
    const opened = yield* api
      .post(
        "/pulls",
        {
          head: ref,
          base: branch,
          title,
          body: `This changes ${input.path} at ${input.base.slice(0, 8)}. Machines pick up the change on their next successful rig sync after the merge.`,
        },
        pull,
      )
      .pipe(
        Effect.mapError(
          () =>
            new ConfigError({
              status: 502,
              message: `Created ${ref}. Check GitHub for its pull request before retrying.`,
            }),
        ),
      );
    return yield* remember(input.path, ref, opened);
  });

  const pending = new Set<string>();
  const claim = (path: string) =>
    Effect.suspend(() => {
      if (pending.has(path))
        return Effect.fail(new ConfigError({ status: 409, message: "This file is already being submitted" }));
      pending.add(path);
      return Effect.void;
    });
  const propose = (input: typeof edit.Type) =>
    Effect.acquireUseRelease(
      claim(input.path),
      () => submit(input),
      () => Effect.sync(() => pending.delete(input.path)),
    );

  // Undefined means GitHub could not say, which the rollout reports as unknown.
  const contains = (merge: string, head?: string | null) => {
    if (!head || !isCommit(head)) return Effect.succeed(undefined);
    if (merge === head) return Effect.succeed(true);
    return Cache.get(descendants, `${merge}...${head}`).pipe(Effect.orElseSucceed(() => undefined));
  };

  const placement = Effect.fn("GitHub.placement")(function* (merge: string, host: Host) {
    const report = host.report && "health" in host.report ? host.report : null;
    const applied = yield* contains(merge, report?.apply.state === "ok" ? report.apply.head : null);
    if (applied) return "applied";
    const present = yield* contains(merge, host.info?.configHead ?? report?.repo.head);
    if (present) return "checkedOut";
    return present === undefined && applied === undefined ? "unknown" : "behind";
  });

  const rollout = Effect.fn("GitHub.rollout")(function* (change: Change, hosts: () => Host[]) {
    const { merge } = change;
    const places = merge
      ? yield* Effect.forEach(
          hosts(),
          (host) => Effect.map(placement(merge, host), (place) => ({ id: host.id, place })),
          { concurrency: 4 },
        )
      : [];
    const at = (place: (typeof places)[number]["place"]) => places.filter((p) => p.place === place).map((p) => p.id);
    return { ...change, applied: at("applied"), checkedOut: at("checkedOut"), unknown: at("unknown") };
  });

  const catalog = Effect.fn("GitHub.catalog")(function* () {
    const rows = yield* Effect.sync(() => latest.all(repo));
    let fleet: Host[] | undefined;
    const hosts = () => (fleet ??= store.hosts());
    const [current, changes] = yield* Effect.all(
      [
        load(),
        Effect.forEach(
          rows,
          Effect.fnUntraced(function* (row) {
            const saved = yield* Effect.orDie(Schema.decodeUnknownEffect(stored)(row.body));
            const change =
              saved.state === "open"
                ? yield* Effect.flatMap(api.get(`/pulls/${saved.number}`, pull), (response) =>
                    remember(saved.path, saved.branch, response),
                  )
                : saved;
            return yield* rollout(change, hosts);
          }),
          { concurrency: 2 },
        ),
      ],
      { concurrency: "unbounded" },
    );
    return { base: current.base, files: [...current.files], repo, changes } satisfies Catalog;
  });

  const run = <A>(effect: Effect.Effect<A, ConfigError | ProviderError, Transport>) =>
    runtime.runPromise(Effect.mapError(effect, response));

  return {
    catalog: () => run(catalog()),
    propose: (input: typeof edit.Type) => run(propose(input)),
    file: (base: string, path: string) => run(file(base, path)),
  };
}
