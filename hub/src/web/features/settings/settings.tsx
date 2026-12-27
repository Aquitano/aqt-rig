import { useState, type ReactNode } from "react";
import { Link, Outlet } from "@tanstack/react-router";
import { useMutation } from "@tanstack/react-query";
import type { ClientRef } from "../../../contract";
import { offline, reportsOnly } from "../../../domain/fleet";
import { message, paths, requests, useHub, useTheme, type Page, type Theme } from "../../hub";
import { Badge, Code, download, Modal } from "../../ui";
import { Bars, Bot, Branch, Download, Network, pageIcons, Plus, Prompt, type Icon } from "../../ui/icons";
import { ago, standing } from "../shared";
import skill from "../../../../skills/rig-hub/SKILL.md?raw";

const settingsPages = ["Machine access", "Command line", "Integrations", "Appearance"] as const satisfies ReadonlyArray<Page>;

/** The settings, one page per subject, with their own menu beside them. */
export function Settings() {
  return (
    <div className="settings">
      <nav aria-label="Settings">
        {settingsPages.map((name) => {
          const Icon = pageIcons[name];
          return (
            <Link key={name} to={paths[name]} activeOptions={{ exact: true, includeSearch: false }}>
              <Icon />
              {name}
            </Link>
          );
        })}
      </nav>
      <div className="settings-page">
        <Outlet />
      </div>
    </div>
  );
}

function Intro({ title, children }: { title: Page; children: ReactNode }) {
  return (
    <header>
      <h2>{title}</h2>
      <p>{children}</p>
    </header>
  );
}

function Group({ title, count, action, children }: { title?: string; count?: number; action?: ReactNode; children: ReactNode }) {
  return (
    <section>
      {title && (
        <div className="group-title">
          <h3>
            {title} {count !== undefined && <small>{count}</small>}
          </h3>
          {action}
        </div>
      )}
      <ul className="group">{children}</ul>
    </section>
  );
}

function Setting({
  lead,
  title,
  about,
  wide = false,
  children,
  more,
}: {
  lead?: ReactNode;
  title: ReactNode;
  about: ReactNode;
  /** The controls go under the text on a phone. */
  wide?: boolean;
  /** The controls at the end of the row. */
  children?: ReactNode;
  /** What a control of the row unfolds under it. */
  more?: ReactNode;
}) {
  return (
    <li className={wide ? "setting wide" : "setting"}>
      <div className="setting-row">
        {lead}
        <div className="setting-text">
          <strong>{title}</strong>
          <p>{about}</p>
        </div>
        <div className="setting-actions">{children}</div>
      </div>
      {more && <div className="setting-more">{more}</div>}
    </li>
  );
}

const counted = (n: number, name: string) => `${n}\u{a0}${name}${n === 1 ? "" : "s"}`;

/** What the hub does to a client's jobs when its token goes, as the hub's store.revoke does it. */
function useConsequence({ id, kind }: ClientRef) {
  const { jobs, workload } = useHub();
  if (kind === "submitter") {
    return "Every CLI or agent that uses it loses access at once. Jobs it already sent keep running.";
  }
  const active = workload.workers.find((w) => w.machine.name === id)?.assigned.length ?? 0;
  const pinned = jobs.filter((job) => job.state === "queued" && job.pin === id).length;
  return [
    "The machine leaves the fleet at once, and its worker can no longer connect.",
    active > 0 && `${counted(active, "active job")} will be marked lost.`,
    pinned > 0 && `${counted(pinned, "queued job")} pinned to it will be cancelled.`,
    "Its report history stays in the hub.",
  ]
    .filter(Boolean)
    .join(" ");
}

function RevokeDialog({ client, close }: { client: ClientRef; close: () => void }) {
  const { refresh } = useHub();
  const consequence = useConsequence(client);
  const revoke = useMutation({
    mutationFn: () => requests.revoke(client),
    onSuccess: () => {
      refresh();
      close();
    },
  });
  return (
    <Modal title={`Revoke ${client.id}?`} close={close}>
      <p>{consequence}</p>
      {revoke.isError && <p role="alert">{message(revoke.error)}</p>}
      <div className="actions">
        <button type="button" className="action" data-autofocus onClick={close}>
          Cancel
        </button>
        <button type="button" className="action danger" aria-disabled={revoke.isPending} onClick={() => !revoke.isPending && revoke.mutate()}>
          {revoke.isPending ? "Revoking" : "Revoke token"}
        </button>
      </div>
    </Modal>
  );
}

function Revoke(client: ClientRef) {
  const [asking, ask] = useState(false);
  return (
    <>
      <button type="button" className="action plain" aria-label={`Revoke ${client.id}`} aria-haspopup="dialog" onClick={() => ask(true)}>
        Revoke
      </button>
      {asking && <RevokeDialog client={client} close={() => ask(false)} />}
    </>
  );
}

export function MachineAccess() {
  const { devices, open, now } = useHub();
  return (
    <>
      <Intro title="Machine access">
        Each machine connects to the hub with its own token. The hub never logs in to a machine.
      </Intro>
      <Group
        title="Machines"
        count={devices.length}
        action={
          <button type="button" className="action primary" onClick={() => open("Connect")}>
            <Plus size={14} /> Connect machine
          </button>
        }
      >
        {devices.map((m) => {
          const { label, tone } = standing(m);
          const seen = reportsOnly(m.host) ? m.host.lastReport?.at : m.host.seen;
          return (
            <Setting
              key={m.name}
              lead={<Badge machine={m} />}
              title={
                <button type="button" onClick={() => open(m)}>
                  {m.name}
                </button>
              }
              about={
                <>
                  <i className={`dot ${tone}`} /> {label}
                  {seen && (
                    <span className="heard">
                      {" · "}
                      {offline(m) ? "last heard" : "heard"} {ago(now, seen)}
                    </span>
                  )}
                  {m.system && ` · ${m.system}`}
                </>
              }
            >
              <Revoke id={m.name} kind="worker" />
            </Setting>
          );
        })}
        {!devices.length && <li className="group-empty">No machine has a token yet.</li>}
      </Group>
    </>
  );
}

export function CommandLine() {
  const { real, open } = useHub();
  const submitters = real?.submitters ?? [];
  return (
    <>
      <Intro title="Command line">Send, follow and cancel Forge jobs from a terminal, a script or a coding agent.</Intro>
      <Group
        title="Tokens"
        count={submitters.length}
        action={
          <button type="button" className="action primary" onClick={() => open("New CLI token")}>
            <Plus size={14} /> New token
          </button>
        }
      >
        {submitters.map((id) => (
          <Setting key={id} lead={<Prompt />} title={id} about="Can view, queue and cancel jobs on every machine">
            <Revoke id={id} kind="submitter" />
          </Setting>
        ))}
        {!submitters.length && <li className="group-empty">No tokens yet. The CLI needs one to reach this hub.</li>}
      </Group>
      <Group title="Downloads">
        <Setting lead={<Prompt />} title="CLI" about="rig-hub.cjs, a single file that runs with Node 26">
          <a className="action" download href="/rig-hub.cjs" aria-label="Download the CLI">
            <Download size={14} /> Download
          </a>
        </Setting>
        <Setting lead={<Bot />} title="Agent skill" about="SKILL.md, which teaches a coding agent to use the CLI">
          <button type="button" className="action" aria-label="Download the agent skill" onClick={() => download("SKILL.md", skill)}>
            <Download size={14} /> Download
          </button>
        </Setting>
      </Group>
    </>
  );
}

type Service = {
  name: string;
  icon: Icon;
  /** The settings section that links it, as it would appear in the settings file. */
  example: object;
  reads: string;
  shows: ReadonlyArray<Page>;
  state: { linked: false } | { linked: true; at?: number; error?: string };
};

const feed = (source: { at: number; error?: string } | null): Service["state"] =>
  source ? { linked: true, at: source.at, error: source.error } : { linked: false };

function Integration({ name, icon: Icon, example, reads, shows, state }: Service) {
  const { now } = useHub();
  const [unfolded, unfold] = useState(false);
  const status = !state.linked
    ? { tone: "muted", label: "Not linked" }
    : state.error
      ? { tone: "amber", label: "Could not refresh" }
      : { tone: "green", label: state.at === undefined ? "Linked" : `Linked · read ${ago(now, state.at)}` };
  return (
    <Setting
      wide={shows.length > 1}
      lead={<Icon />}
      title={name}
      about={
        <>
          <span className={status.tone}>
            <i className="dot" /> {status.label}
          </span>
          <br />
          {state.linked && state.error ? `${state.error} ` : reads}
        </>
      }
      more={
        unfolded &&
        !state.linked && (
          <>
            <p>Add this section to the hub’s settings file, then restart the hub. The hub reads the paths on its own host.</p>
            <Code>{JSON.stringify(example, null, 2)}</Code>
          </>
        )
      }
    >
      {state.linked ? (
        shows.map((page) => (
          <Link key={page} className="action" to={paths[page]}>
            Open {page}
          </Link>
        ))
      ) : (
        <button type="button" className="action" aria-label={`Set up ${name}`} aria-expanded={unfolded} onClick={() => unfold(!unfolded)}>
          {unfolded ? "Hide setup" : "Set up"}
        </button>
      )}
    </Setting>
  );
}

export function Integrations() {
  const { sources, real } = useHub();
  const services: ReadonlyArray<Service> = [
    {
      name: "CLIProxyAPI",
      icon: Network,
      example: { router: { url: "https://proxy.example", keyFile: "/run/hub/router.token" } },
      reads: "Lists the proxy’s models and measures how fast it answers.",
      shows: ["Router"],
      state: sources.router ? feed(sources.router) : sources.traffic ? { linked: true } : { linked: false },
    },
    {
      name: "Turnstash",
      icon: Bars,
      example: { turnstash: { url: "https://turnstash.example", tokenFile: "/run/hub/turnstash.token" } },
      reads: "Reads token usage and session metadata, never titles or messages.",
      shows: ["Tokens", "Traces"],
      state: feed(sources.turnstash),
    },
    {
      name: "GitHub config repository",
      icon: Branch,
      example: { github: { repo: "owner/config", branch: "main", tokenFile: "/run/hub/github.token" } },
      reads: "Compares agent files on each machine and opens pull requests you approve.",
      shows: ["Agents"],
      state: { linked: !!real?.config },
    },
  ];
  return (
    <>
      <Intro title="Integrations">Services the hub reads from. You link them in the hub’s settings file.</Intro>
      <Group>
        {services.map((service) => (
          <Integration key={service.name} {...service} />
        ))}
      </Group>
    </>
  );
}

const looks = {
  dark: { chrome: "#0a0a0b", panel: "#161618", line: "#2b2b2e", text: "#8b8c90", accent: "#98bcfa" },
  light: { chrome: "#ececee", panel: "#fdfdfd", line: "#dcdce0", text: "#a2a5ab", accent: "#5884d4" },
};

/** The dashboard in one theme, drawn small. `from` cuts off its left part, for the half of System that shows the other theme. */
function Miniature({ theme, from = 0 }: { theme: Theme; from?: number }) {
  const look = looks[theme];
  return (
    <svg x={from} y="0" width={200 - from} height="124" viewBox={`${from} 0 ${200 - from} 124`}>
      <rect width="200" height="124" fill={look.chrome} />
      <rect x="52" y="8" width="160" height="124" rx="6" fill={look.panel} stroke={look.line} />
      <g fill={look.text}>
        {[14, 30, 40, 50, 60].map((y, i) => (
          <rect key={y} x="12" y={y} width={[22, 28, 20, 26, 18][i]} height="4" rx="2" opacity={i === 1 ? 1 : 0.5} />
        ))}
        <rect x="64" y="19" width="34" height="5" rx="2.5" />
        {[76, 90, 104].map((y) => (
          <rect key={y} x="64" y={y} width="118" height="4" rx="2" opacity=".4" />
        ))}
      </g>
      {[64, 106, 148].map((x, i) => (
        <g key={x}>
          <rect x={x} y="36" width="36" height="28" rx="4" fill="none" stroke={look.line} />
          <rect x={x + 6} y="52" width={[20, 12, 16][i]} height="4" rx="2" fill={look.accent} />
        </g>
      ))}
    </svg>
  );
}

const themes = [
  { name: "System", value: null },
  { name: "Light", value: "light" },
  { name: "Dark", value: "dark" },
] as const;

export function Appearance() {
  const [, setTheme, picked] = useTheme();
  return (
    <>
      <Intro title="Appearance">Saved in this browser. Other devices keep their own choice.</Intro>
      <section>
        <div className="group-title">
          <h3 id="theme">Theme</h3>
        </div>
        <div className="themes" role="radiogroup" aria-labelledby="theme">
          {themes.map(({ name, value }) => (
            <label key={name}>
              <input type="radio" name="theme" className="tw:sr-only" checked={picked === value} onChange={() => setTheme(value)} />
              <svg viewBox="0 0 200 124" aria-hidden="true">
                <Miniature theme={value ?? "light"} />
                {value === null && <Miniature theme="dark" from={100} />}
              </svg>
              {name}
            </label>
          ))}
        </div>
      </section>
    </>
  );
}
