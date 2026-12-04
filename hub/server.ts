import { Database } from "bun:sqlite";
import { mkdirSync, existsSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { randomBytes } from "node:crypto";
import type { Status } from "../internal/rigts/status.ts";

const env = (name: string, fallback?: string): string => {
  const value = process.env[name] ?? fallback;
  if (value === undefined) throw new Error(`hub: set ${name}`);
  return value;
};

const host = env("HUB_HOST", "127.0.0.1");
const port = Number(env("HUB_PORT", "8787"));
const dataDir = resolve(env("HUB_DATA"));
const upstream = env("HUB_UPSTREAM");
const binary = resolve(env("HUB_BINARY"));
const publicUrl = env("HUB_URL", `http://${host}:${port}`);
const clone = resolve(env("HUB_REPO", join(dataDir, "config-repo")));
const hubHome = join(dataDir, "home");
mkdirSync(hubHome, { recursive: true });

const db = new Database(join(dataDir, "hub.db"), { create: true });
db.run(`create table if not exists tokens (token text primary key, profile text not null, created_at integer not null, machine_id text)`);
db.run(`create table if not exists machines (id text primary key, hostname text not null, enrolled_profile text not null, report_token text not null unique, enrolled_at integer not null)`);
db.run(`create table if not exists reports (id integer primary key, machine_id text not null, received_at integer not null, event text, source text, user_agent text, body text not null)`);
db.run(`create table if not exists clock (offset_ms integer not null)`);
if (!db.query("select 1 from clock").get()) db.run("insert into clock values (0)");

const now = () => Date.now() + (db.query("select offset_ms as o from clock").get() as { o: number }).o;

type Machine = { id: string; hostname: string; enrolled_profile: string; report_token: string; enrolled_at: number };
type ReportRow = { id: number; machine_id: string; received_at: number; event: string; source: string; user_agent: string; body: string };

const binarySha = new Bun.CryptoHasher("sha256").update(readFileSync(binary)).digest("hex");

const run = async (cmd: string[], cwd = dataDir) => {
  const proc = Bun.spawn(cmd, { cwd, stdout: "pipe", stderr: "pipe", stdin: "ignore", env: { ...process.env, GIT_TERMINAL_PROMPT: "0" } });
  const [out, err, code] = await Promise.all([new Response(proc.stdout).text(), new Response(proc.stderr).text(), proc.exited]);
  if (code !== 0) throw new Error(`${cmd.join(" ")} exited ${code}: ${err.trim() || out.trim()}`);
  return out;
};
const git = (...args: string[]) => run(["git", "-C", clone, "-c", "user.name=aqt-rig hub", "-c", "user.email=hub@localhost", ...args]);
const rig = (...args: string[]) => run([binary, "--home", hubHome, "--repo", clone, ...args]);

let repoQueue: Promise<unknown> = Promise.resolve();
const withRepo = <T>(work: () => Promise<T>): Promise<T> => {
  const next = repoQueue.then(work, work);
  repoQueue = next.catch(() => {});
  return next;
};

const createRepo = () =>
  withRepo(async () => {
    if (existsSync(join(clone, "rig.yaml"))) throw new Error(`${clone} already holds a config repo`);
    mkdirSync(dirname(clone), { recursive: true });
    await run([binary, "--home", hubHome, "new", clone, "--secrets", "none", "--yes"]);
    await git("add", "-A");
    await git("commit", "-m", "chore: start the config repo from aqt-rig new");
    await git("remote", "add", "origin", upstream);
    await git("push", "-u", "origin", "HEAD");
    return (await git("rev-parse", "HEAD")).trim();
  });

const commitFiles = (files: Record<string, string>, message: string) =>
  withRepo(async () => {
    await git("pull", "--rebase", "--quiet");
    for (const [path, content] of Object.entries(files)) {
      const target = resolve(clone, path);
      if (!target.startsWith(clone + "/")) throw new Error(`${path} is outside the repo`);
      mkdirSync(dirname(target), { recursive: true });
      writeFileSync(target, content);
    }
    if (Object.keys(files).some((p) => p.endsWith(".ts") && !p.startsWith("extensions/"))) await rig("build");
    await git("add", "-A");
    if ((await git("status", "--porcelain")).trim() === "") return (await git("rev-parse", "HEAD")).trim();
    await git("commit", "-m", message);
    await git("push", "--quiet");
    return (await git("rev-parse", "HEAD")).trim();
  });

const readYaml = (path: string): unknown => (existsSync(path) ? Bun.YAML.parse(readFileSync(path, "utf8")) : undefined);

const profiles = (): { name: string; os: string }[] => {
  const lock = readYaml(join(clone, "rig.lock.yaml")) ?? readYaml(join(clone, ".rig", "rig.lock.yaml")) ?? readYaml(join(clone, "rig.yaml"));
  const declared = (lock as { profiles?: Record<string, { os: string }> } | undefined)?.profiles ?? {};
  return Object.entries(declared).map(([name, p]) => ({ name, os: p.os }));
};

const assignments = (): Record<string, string> => (readYaml(join(clone, "machines.yaml")) as Record<string, string> | undefined) ?? {};

const assign = (id: string, profile: string) => {
  if (!profiles().some((p) => p.name === profile)) throw new Error(`the repo declares no profile ${profile}`);
  const next = { ...assignments(), [id]: profile };
  const text = Object.keys(next).sort().map((k) => `${k}: ${next[k]}\n`).join("");
  return commitFiles({ "machines.yaml": text }, `chore(fleet): assign ${id} to ${profile}`);
};

const newId = () => `m-${randomBytes(3).toString("hex")}`;
const newSecret = () => randomBytes(24).toString("base64url");

const enroll = (token: string, hostname: string) => {
  const row = db.query("select * from tokens where token = ?").get(token) as { profile: string; machine_id: string | null } | null;
  if (!row || row.machine_id) return null;
  const machine: Machine = { id: newId(), hostname, enrolled_profile: row.profile, report_token: newSecret(), enrolled_at: now() };
  db.transaction(() => {
    db.query("insert into machines values ($id, $hostname, $enrolled_profile, $report_token, $enrolled_at)").run({
      $id: machine.id, $hostname: machine.hostname, $enrolled_profile: machine.enrolled_profile, $report_token: machine.report_token, $enrolled_at: machine.enrolled_at,
    });
    db.query("update tokens set machine_id = ? where token = ?").run(machine.id, token);
  })();
  return machine;
};

const installScript = (token: string) => `#!/bin/sh
set -eu
hub='${publicUrl}'
token='${token}'
sha='${binarySha}'
home="\${AQT_RIG_HOME:-$HOME}"
bin="$home/.local/bin"
conf="$home/.config/aqt-rig"
mkdir -p "$bin" "$conf"
tmp="$(mktemp)"
curl -fsS "$hub/download/aqt-rig" -o "$tmp"
if [ "$(sha256sum "$tmp" | cut -d' ' -f1)" != "$sha" ]; then echo "aqt-rig: checksum does not match $sha" >&2; rm -f "$tmp"; exit 1; fi
chmod 755 "$tmp"
mv "$tmp" "$bin/aqt-rig"
answer="$(curl -fsS -X POST "$hub/api/enroll?format=sh" -H 'Content-Type: application/json' -d "{\\"token\\":\\"$token\\",\\"hostname\\":\\"$(hostname)\\"}")"
field() { printf '%s\\n' "$answer" | sed -n "s/^$1=//p"; }
id="$(field id)"; profile="$(field profile)"; upstream="$(field upstream)"; report_url="$(field report_url)"
printf 'id: %s\\nreport:\\n  url: %s\\n' "$id" "$report_url" > "$conf/machine.yaml"
(umask 077; field report_token > "$conf/report.token")
echo "enrolled as $id with profile $profile"
"$bin/aqt-rig" --home "$home" init "$upstream" --profile "$profile" --no-timer
`;

type Row = {
  machine: Machine;
  last?: ReportRow;
  status?: Status;
  assigned?: string;
  quiet: boolean;
};

const fleet = (): Row[] => {
  const assigned = assignments();
  const machines = db.query("select * from machines order by enrolled_at").all() as Machine[];
  return machines.map((machine) => {
    const last = db.query("select * from reports where machine_id = ? order by id desc limit 1").get(machine.id) as ReportRow | null;
    const status = last ? (JSON.parse(last.body) as Status) : undefined;
    const interval = (status?.sync.interval_seconds ?? 3600) * 1000;
    const quiet = now() - (last?.received_at ?? machine.enrolled_at) > 3 * interval;
    return { machine, last: last ?? undefined, status, assigned: assigned[machine.id], quiet };
  });
};

const h = (value: unknown) =>
  String(value ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]!);

const ago = (ms: number | undefined) => {
  if (ms === undefined) return "never";
  const s = Math.round((now() - ms) / 1000);
  if (s < 60) return `${s}s ago`;
  if (s < 3600) return `${Math.round(s / 60)}m ago`;
  if (s < 86400) return `${Math.round(s / 3600)}h ago`;
  return `${Math.round(s / 86400)}d ago`;
};

const tone = (state: string | undefined) =>
  state === "ok" ? "good" : state === "offline" || state === "held-back" || state === "never" ? "warn" : state ? "bad" : "warn";
const badge = (text: string, kind = tone(text)) => `<span class="badge ${kind}">${h(text)}</span>`;

const page = (title: string, body: string) => `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>${h(title)}</title>
<style>
:root{--bg:#f7f7f5;--fg:#1c1c1a;--muted:#6b6b66;--line:#e2e2dc;--card:#fff;--good:#1f7a3a;--good-bg:#e3f3e7;--warn:#8a5a00;--warn-bg:#fbf0d9;--bad:#a12622;--bad-bg:#f8e1df;--quiet:#4b4f9a;--quiet-bg:#e6e7f7}
@media (prefers-color-scheme:dark){:root{--bg:#141413;--fg:#ececea;--muted:#9a9a94;--line:#2c2c29;--card:#1c1c1a;--good:#7ad19a;--good-bg:#173322;--warn:#e7b85a;--warn-bg:#3a2c10;--bad:#f08a84;--bad-bg:#3d1816;--quiet:#a9adf5;--quiet-bg:#23254a}}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--fg);font:14px/1.45 ui-sans-serif,system-ui,sans-serif}
main{max-width:1200px;margin:0 auto;padding:24px 16px}h1{font-size:20px;margin:0 0 4px}h2{font-size:15px;margin:28px 0 8px}
a{color:inherit}.muted{color:var(--muted)}code,.mono{font-family:ui-monospace,SFMono-Regular,monospace;font-size:12.5px}
table{width:100%;border-collapse:collapse;background:var(--card);border:1px solid var(--line);border-radius:8px;overflow:hidden}
th,td{text-align:left;padding:8px 10px;border-bottom:1px solid var(--line);vertical-align:top}th{font-weight:600;font-size:12px;color:var(--muted);text-transform:uppercase;letter-spacing:.03em}
tr:last-child td{border-bottom:0}.wrap{overflow-x:auto}
.badge{display:inline-block;padding:1px 8px;border-radius:999px;font-size:12px;font-weight:600}
.good{color:var(--good);background:var(--good-bg)}.warn{color:var(--warn);background:var(--warn-bg)}.bad{color:var(--bad);background:var(--bad-bg)}.quiet{color:var(--quiet);background:var(--quiet-bg)}
.card{background:var(--card);border:1px solid var(--line);border-radius:8px;padding:14px 16px}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(220px,1fr));gap:12px}
dl{margin:0;display:grid;grid-template-columns:max-content 1fr;gap:4px 14px}dt{color:var(--muted)}dd{margin:0}
form{display:flex;gap:8px;align-items:center;flex-wrap:wrap}select,button{font:inherit;padding:5px 10px;border-radius:6px;border:1px solid var(--line);background:var(--card);color:var(--fg)}button{cursor:pointer;font-weight:600}
pre{white-space:pre-wrap;word-break:break-all;margin:6px 0 0;max-height:360px;overflow:auto}
.cmd{background:var(--card);border:1px solid var(--line);border-radius:6px;padding:10px 12px;word-break:break-all}
</style></head><body><main>${body}</main></body></html>`;

const reasonText = (s?: Status) => (s?.sync.reason ? `${s.sync.reason.code}: ${s.sync.reason.message}` : "");

const fleetPage = (enrollCommand?: string) => {
  const rows = fleet();
  const options = profiles().map((p) => `<option value="${h(p.name)}">${h(p.name)} (${h(p.os)})</option>`).join("");
  const body = rows
    .map(({ machine, last, status: s, assigned, quiet }) => {
      const failed = s?.extensions.failed ?? [];
      const inTheWay = s?.apply.in_the_way ?? [];
      const pending = assigned && s && s.machine.profile !== assigned;
      return `<tr>
<td><a class="mono" href="/machines/${h(machine.id)}">${h(machine.id)}</a><div class="muted">${h(s?.machine.name ?? machine.hostname)}</div></td>
<td>${h(s?.machine.profile ?? machine.enrolled_profile)} <span class="muted">${h(s?.machine.profile_source ?? "")}</span>${pending ? `<div>${badge(`assigned ${assigned}, not applied yet`, "warn")}</div>` : ""}</td>
<td>${h(s?.machine.os ?? "")}</td>
<td class="mono">${h(s?.machine.aqt_rig_version.split(" (")[0] ?? "")}</td>
<td>${quiet ? badge("quiet", "quiet") + " " : ""}${h(ago(last?.received_at))}<div class="muted">${h(last ? `${last.event}, ${last.source}, timer ${s?.timer.state}` : "no report yet")}</div></td>
<td>${s ? badge(s.sync.state) : ""}<div class="muted">${h(reasonText(s))}</div></td>
<td>${s ? badge(s.apply.state) : ""}${s?.apply.error ? `<div class="muted">${h(s.apply.error)}</div>` : ""}</td>
<td class="mono">${inTheWay.map((p) => h(p)).join("<br>") || `<span class="muted">none</span>`}</td>
<td>${failed.map((f) => `${badge(f.name, "bad")} <span class="muted">${h(f.event)}: ${h(f.error)}</span>`).join("<br>") || `<span class="muted">none</span>`}</td>
</tr>`;
    })
    .join("");
  return page(
    "aqt-rig fleet",
    `<h1>Fleet</h1><p class="muted">${rows.length} machines, config repo <code>${h(upstream)}</code></p>
<div class="wrap"><table><thead><tr><th>Machine</th><th>Profile</th><th>OS</th><th>Version</th><th>Last seen</th><th>Sync</th><th>Apply</th><th>In the way</th><th>Failed extensions</th></tr></thead>
<tbody>${body || `<tr><td colspan="9" class="muted">No machines yet.</td></tr>`}</tbody></table></div>
<h2>Add a machine</h2>
<div class="card"><form method="post" action="/enroll"><label>Profile <select name="profile">${options}</select></label><button>Make install command</button></form>
${enrollCommand ? `<p>Run this once on the new machine. The token works one time.</p><div class="cmd mono">${h(enrollCommand)}</div>` : ""}</div>`,
  );
};

const machinePage = (id: string) => {
  const row = fleet().find((r) => r.machine.id === id);
  if (!row) return null;
  const { machine, status: s, assigned, quiet, last } = row;
  const reports = db.query("select * from reports where machine_id = ? order by id desc limit 50").all(id) as ReportRow[];
  const options = profiles()
    .map((p) => `<option value="${h(p.name)}"${p.name === (assigned ?? s?.machine.profile) ? " selected" : ""}>${h(p.name)} (${h(p.os)})</option>`)
    .join("");
  const history = reports
    .map((r) => {
      const b = JSON.parse(r.body) as Status;
      return `<tr><td>${h(new Date(r.received_at).toISOString().replace("T", " ").slice(0, 19))}</td><td>${h(r.event)}</td><td>${h(r.source)}</td>
<td>${h(b.machine.profile)} <span class="muted">${h(b.machine.profile_source)}</span></td><td>${badge(b.sync.state)}<div class="muted">${h(reasonText(b))}</div></td><td>${badge(b.apply.state)}</td>
<td class="mono">${h(b.repo.head.slice(0, 8))}</td>
<td><details><summary class="muted">JSON</summary><pre class="mono">${h(JSON.stringify(b, null, 2))}</pre></details></td></tr>`;
    })
    .join("");
  return page(
    `${id} · aqt-rig fleet`,
    `<p><a href="/">Fleet</a></p><h1 class="mono">${h(id)}</h1><p class="muted">${h(s?.machine.name ?? machine.hostname)}, enrolled ${h(ago(machine.enrolled_at))} as ${h(machine.enrolled_profile)}</p>
<div class="grid">
<div class="card"><dl><dt>Profile</dt><dd>${h(s?.machine.profile ?? "")} <span class="muted">${h(s?.machine.profile_source ?? "")}</span></dd>
<dt>Assigned</dt><dd>${h(assigned ?? "none")}</dd><dt>OS</dt><dd>${h(s?.machine.os ?? "")}</dd><dt>Version</dt><dd class="mono">${h(s?.machine.aqt_rig_version ?? "")}</dd></dl></div>
<div class="card"><dl><dt>Last seen</dt><dd>${quiet ? badge("quiet", "quiet") + " " : ""}${h(ago(last?.received_at))}</dd><dt>Sync</dt><dd>${s ? badge(s.sync.state) : ""} <span class="muted">${h(reasonText(s))}</span></dd>
<dt>Apply</dt><dd>${s ? badge(s.apply.state) : ""}</dd><dt>Interval</dt><dd>${h(s ? `${s.sync.interval_seconds}s` : "")}</dd></dl></div>
<div class="card"><dl><dt>In the way</dt><dd class="mono">${(s?.apply.in_the_way ?? []).map(h).join("<br>") || "none"}</dd>
<dt>Extensions</dt><dd>${(s?.extensions.failed ?? []).map((f) => `${h(f.name)}: ${h(f.error)}`).join("<br>") || `<span class="muted">none failed</span>`}</dd>
<dt>Report</dt><dd>${s?.report.error ? h(s.report.error) : `<span class="muted">ok</span>`}</dd></dl></div>
</div>
<h2>Change profile</h2>
<div class="card"><form method="post" action="/machines/${h(id)}/profile"><select name="profile">${options}</select><button>Assign</button>
<span class="muted">Commits machines.yaml and pushes it. The machine applies it at its next sync.</span></form></div>
<h2>Reports</h2><div class="wrap"><table><thead><tr><th>Received</th><th>Event</th><th>Source</th><th>Profile</th><th>Sync</th><th>Apply</th><th>Head</th><th></th></tr></thead><tbody>${history}</tbody></table></div>`,
  );
};

const html = (body: string, status = 200) => new Response(body, { status, headers: { "Content-Type": "text/html; charset=utf-8" } });
const fail = (message: string, status = 400) => Response.json({ error: message }, { status });
const makeToken = (profile: string) => {
  if (!profiles().some((p) => p.name === profile)) return null;
  const token = newSecret();
  db.query("insert into tokens values (?, ?, ?, null)").run(token, profile, now());
  return { token, command: `curl -fsS '${publicUrl}/install.sh?token=${token}' | sh` };
};

Bun.serve({
  hostname: host,
  port,
  routes: {
    "/": () => html(fleetPage()),
    "/enroll": {
      POST: async (req) => {
        const made = makeToken(String((await req.formData()).get("profile")));
        return made ? html(fleetPage(made.command)) : fail("unknown profile");
      },
    },
    "/machines/:id": (req) => {
      const body = machinePage(req.params.id);
      return body ? html(body) : html(page("Not found", "<h1>No such machine</h1>"), 404);
    },
    "/machines/:id/profile": {
      POST: async (req) => {
        const profile = String((await req.formData()).get("profile"));
        try {
          await assign(req.params.id, profile);
        } catch (e) {
          return fail((e as Error).message);
        }
        return Response.redirect(`/machines/${req.params.id}`, 303);
      },
    },
    "/install.sh": (req) => {
      const token = new URL(req.url).searchParams.get("token") ?? "";
      const row = db.query("select machine_id from tokens where token = ?").get(token) as { machine_id: string | null } | null;
      if (!row || row.machine_id) return new Response("echo 'aqt-rig: this install command is unknown or used' >&2; exit 1\n", { status: 404 });
      return new Response(installScript(token), { headers: { "Content-Type": "text/x-shellscript" } });
    },
    "/download/aqt-rig": () => new Response(Bun.file(binary), { headers: { "X-Sha256": binarySha } }),
    "/api/tokens": {
      POST: async (req) => {
        const { profile } = (await req.json()) as { profile: string };
        return Response.json(makeToken(profile) ?? { error: `no profile ${profile}` });
      },
    },
    "/api/enroll": {
      POST: async (req) => {
        const { token, hostname } = (await req.json()) as { token: string; hostname: string };
        const machine = enroll(token, hostname);
        if (!machine) return fail("unknown or used token", 403);
        const answer = { id: machine.id, report_token: machine.report_token, profile: machine.enrolled_profile, upstream, report_url: `${publicUrl}/api/report` };
        if (new URL(req.url).searchParams.get("format") === "sh") return new Response(Object.entries(answer).map(([k, v]) => `${k}=${v}\n`).join(""));
        return Response.json(answer);
      },
    },
    "/api/report": {
      POST: async (req) => {
        const token = req.headers.get("Authorization")?.replace(/^Bearer /, "") ?? "";
        const machine = db.query("select * from machines where report_token = ?").get(token) as Machine | null;
        if (!machine) return fail("unknown token", 401);
        const body = await req.text();
        const parsed = JSON.parse(body) as Status;
        if (parsed.machine.id !== machine.id) console.warn(`report for ${machine.id} names id ${parsed.machine.id}`);
        db.query("insert into reports (machine_id, received_at, event, source, user_agent, body) values (?, ?, ?, ?, ?, ?)").run(
          machine.id, now(), req.headers.get("X-Aqt-Rig-Event"), req.headers.get("X-Aqt-Rig-Source"), req.headers.get("User-Agent"), body,
        );
        return new Response(null, { status: 204 });
      },
    },
    "/api/fleet": () =>
      Response.json(
        fleet().map(({ machine, last, status: s, assigned, quiet }) => ({
          id: machine.id, profile: s?.machine.profile, profile_source: s?.machine.profile_source, assigned, quiet,
          last_seen: last && new Date(last.received_at).toISOString(), event: last?.event, source: last?.source,
          sync: s?.sync.state, reason: s?.sync.reason, apply: s?.apply.state, apply_error: s?.apply.error, in_the_way: s?.apply.in_the_way,
          extensions_failed: s?.extensions.failed, report_error: s?.report.error, files_error: s?.files.error, reports: db.query("select count(*) as n from reports where machine_id = ?").get(machine.id),
        })),
      ),
    "/api/repo/create": { POST: async () => Response.json({ head: await createRepo() }) },
    "/api/repo/commit": {
      POST: async (req) => {
        const { files, message } = (await req.json()) as { files: Record<string, string>; message: string };
        try {
          return Response.json({ head: await commitFiles(files, message) });
        } catch (e) {
          return fail((e as Error).message, 500);
        }
      },
    },
    "/api/dev/advance": {
      POST: async (req) => {
        const { seconds } = (await req.json()) as { seconds: number };
        db.query("update clock set offset_ms = offset_ms + ?").run(seconds * 1000);
        return Response.json({ now: new Date(now()).toISOString() });
      },
    },
  },
  error: (e) => fail(e.message, 500),
});

console.log(`hub on ${publicUrl}, binary sha256 ${binarySha}`);
