import { randomUUID } from "node:crypto";
import { HTTPException } from "hono/http-exception";
import { z } from "zod";
import { commit } from "../contract.ts";
import { bearer, type Settings } from "./sources.ts";
import type { Store } from "./store.ts";

export const edit = z.object({
  base: commit,
  path: z.string().min(1).max(512),
  text: z
    .string()
    .min(1)
    .max(256 * 1024),
});
export type RepoFile = { path: string; sha: string };
export type Change = {
  number: number;
  path: string;
  url: string;
  branch: string;
  state: "open" | "closed" | "merged";
  merge: string | null;
};
export type Catalog = {
  repo: string;
  base: string;
  files: RepoFile[];
  changes: (Change & { applied: string[]; checkedOut: string[]; unknown: string[] })[];
};

const reference = z.object({ sha: commit });
const tree = z.object({
  truncated: z.boolean(),
  tree: z.array(z.object({ path: z.string(), type: z.string(), mode: z.string(), sha: commit })),
});
const blob = z.object({ content: z.string(), encoding: z.literal("base64") });
const pull = z.object({
  number: z.int(),
  html_url: z.url({ protocol: /^https$/ }),
  state: z.enum(["open", "closed"]),
  merged_at: z.string().nullable(),
  merge_commit_sha: commit.nullable(),
});
const conflict = "The config changed since you opened this file. Reload and review the new diff.";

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

export function github(store: Store, config: NonNullable<Settings["github"]>, baseUrl = "https://api.github.com") {
  const { db } = store;
  const { repo, branch } = config;
  const request = async (path: string, value?: unknown) => {
    const response = await fetch(`${baseUrl}/repos/${repo}${path}`, {
      method: value ? "POST" : "GET",
      signal: AbortSignal.timeout(12_000),
      redirect: "error",
      headers: {
        Accept: "application/vnd.github+json",
        Authorization: bearer(config.tokenFile),
        "Content-Type": "application/json",
      },
      body: value ? JSON.stringify(value) : undefined,
    });
    if (!response.ok) throw new HTTPException(502, { message: `GitHub returned ${response.status} for ${path}` });
    return response.json();
  };

  let index: { base: string; files: RepoFile[]; tree: string } | undefined;
  async function load() {
    const tip = z
      .object({ sha: commit, commit: z.object({ tree: reference }) })
      .parse(await request(`/commits/${encodeURIComponent(branch)}`));
    if (index?.base === tip.sha) return index;
    const entries = tree.parse(await request(`/git/trees/${tip.commit.tree.sha}?recursive=1`));
    if (entries.truncated) throw new HTTPException(502, { message: "GitHub returned an incomplete config tree" });
    const files = entries.tree
      .filter((f) => f.type === "blob" && f.mode === "100644" && allowed(f.path))
      .map(({ path, sha }) => ({ path, sha }));
    index = { base: tip.sha, files, tree: tip.commit.tree.sha };
    return index;
  }

  async function file(base: string, path: string) {
    const current = await load();
    if (current.base !== base) throw new HTTPException(409, { message: conflict });
    const item = current.files.find((f) => f.path === path);
    if (!item) throw new HTTPException(404, { message: "Unknown config file" });
    const data = blob.parse(await request(`/git/blobs/${item.sha}`));
    const text = Buffer.from(data.content, "base64").toString("utf8");
    if (text.length > 256 * 1024 || text.includes("\0"))
      throw new HTTPException(422, { message: "Choose a text file up to 256 KiB" });
    return { text, tree: current.tree };
  }

  function remember(path: string, ref: string, response: z.infer<typeof pull>) {
    const change: Change = {
      number: response.number,
      url: response.html_url,
      path,
      branch: ref,
      state: response.merged_at ? "merged" : response.state,
      merge: response.merged_at ? response.merge_commit_sha : null,
    };
    db.prepare("INSERT OR REPLACE INTO changes(repo, number, body) VALUES(?,?,?)").run(
      repo,
      change.number,
      JSON.stringify(change),
    );
    return change;
  }

  const pending = new Set<string>();
  async function propose(input: z.infer<typeof edit>) {
    if (pending.has(input.path)) throw new HTTPException(409, { message: "This file is already being submitted" });
    pending.add(input.path);
    try {
      const current = await file(input.base, input.path);
      if (current.text === input.text) throw new HTTPException(422, { message: "The file has no changes" });
      const title = `feat(agents): update ${input.path}`;
      const next = reference.parse(
        await request("/git/trees", {
          base_tree: current.tree,
          tree: [{ path: input.path, mode: "100644", type: "blob", content: input.text }],
        }),
      );
      const revision = reference.parse(
        await request("/git/commits", { message: title, tree: next.sha, parents: [input.base] }),
      );
      const ref = `rig/agents-${randomUUID().slice(0, 12)}`;
      await request("/git/refs", { ref: `refs/heads/${ref}`, sha: revision.sha });
      try {
        const response = pull.parse(
          await request("/pulls", {
            head: ref,
            base: branch,
            title,
            body: `This changes ${input.path} at ${input.base.slice(0, 8)}. Machines pick up the change on their next successful rig sync after the merge.`,
          }),
        );
        return remember(input.path, ref, response);
      } catch {
        throw new HTTPException(502, {
          message: `Created ${ref}. Check GitHub for its pull request before retrying.`,
        });
      }
    } finally {
      pending.delete(input.path);
    }
  }

  const descendants = new Map<string, boolean>();
  async function contains(merge: string, head?: string | null) {
    if (!head || !commit.safeParse(head).success) return;
    if (merge === head) return true;
    const range = `${merge}...${head}`;
    if (!descendants.has(range)) {
      try {
        const result = z.object({ status: z.string() }).parse(await request(`/compare/${range}?per_page=1`));
        descendants.set(range, result.status === "ahead" || result.status === "identical");
      } catch {
        return;
      }
    }
    return descendants.get(range);
  }

  async function rollout(change: Change, hosts: ReturnType<Store["snapshot"]>["hosts"]) {
    const applied: string[] = [];
    const checkedOut: string[] = [];
    const unknown: string[] = [];
    if (change.merge)
      for (const host of hosts) {
        const report = host.report && "health" in host.report ? host.report : null;
        const ok = await contains(change.merge, report?.apply.state === "ok" ? report.apply.head : null);
        if (ok) {
          applied.push(host.id);
          continue;
        }
        const present = await contains(change.merge, host.info?.configHead ?? report?.repo.head);
        if (present) checkedOut.push(host.id);
        else if (present === undefined && ok === undefined) unknown.push(host.id);
      }
    return { ...change, applied, checkedOut, unknown };
  }

  async function catalog(): Promise<Catalog> {
    const { base, files } = await load();
    const rows = db.prepare("SELECT body FROM changes WHERE repo=? ORDER BY number DESC LIMIT 10").all(repo);
    const changes = [];
    const { hosts } = store.snapshot();
    for (const row of rows) {
      let change: Change = JSON.parse(String(row.body));
      if (change.state === "open") {
        change = remember(change.path, change.branch, pull.parse(await request(`/pulls/${change.number}`)));
      }
      changes.push(await rollout(change, hosts));
    }
    return { base, files, repo, changes };
  }
  return { catalog, propose, file };
}
