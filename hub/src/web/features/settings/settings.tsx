import { Link } from "@tanstack/react-router";
import { ChevronRight, Download } from "lucide-react";
import { paths, useHub, type Page } from "../../hub";
import { Code, download } from "../../ui";
import { Plus } from "../../ui/icons";
import { Credentials } from "../quick-view/credentials";
import { ago } from "../shared";
import skill from "../../../../skills/rig-hub/SKILL.md?raw";

function ClientAccess() {
  const { devices, real, open } = useHub();
  const submitters = real?.submitters ?? [];
  return (
    <section>
      <div className="section-title">
        <h2>Client access</h2>
        <small>{devices.length + submitters.length} tokens</small>
      </div>
      <p className="explain">
        Workers connect to the hub, and the hub never logs in to them. Only you can enroll or revoke a client. Revoking
        a worker removes it from the fleet and marks its active jobs as lost. Its report history stays in the hub.
      </p>
      <button type="button" className="action primary" onClick={() => open("Connect")}>
        <Plus size={16} /> Connect machine or CLI
      </button>
      <h3>Workers</h3>
      {devices.map((m) => (
        <Credentials key={m.name} id={m.name} kind="worker" />
      ))}
      {!devices.length && <p className="tw:text-sm tw:text-muted">No worker tokens.</p>}
      <h3>Submitters</h3>
      {submitters.map((id) => (
        <Credentials key={id} id={id} kind="submitter" />
      ))}
      {!submitters.length && <p className="tw:text-sm tw:text-muted">No submitter tokens.</p>}
    </section>
  );
}

function Downloads() {
  return (
    <section>
      <div className="section-title">
        <h2>Downloads</h2>
      </div>
      <p className="explain">
        The CLI queues, follows and cancels Forge jobs with a submitter token. The agent skill teaches a coding agent
        to use it.
      </p>
      <div className="actions tw:justify-start">
        <button type="button" className="action" onClick={() => download("SKILL.md", skill)}>
          <Download size={15} />
          Agent skill
        </button>
        <a className="action" download href="/rig-hub.cjs">
          <Download size={15} />
          CLI
        </a>
      </div>
    </section>
  );
}

type ServiceLink = {
  name: string;
  /** The settings section that links it, as it would appear in the settings file. */
  example: object;
  reads: string;
  shows: Array<Page>;
  state: { linked: false } | { linked: true; at?: number; error?: string };
};

function LinkedService({ name, example, reads, shows, state }: ServiceLink) {
  const { now } = useHub();
  return (
    <div className="linked-service">
      <h3>{name}</h3>
      <span className={!state.linked ? "muted" : state.error ? "amber" : "green"}>
        <i className="dot" /> {!state.linked ? "Not linked" : state.error ? "Could not refresh" : "Linked"}
        {state.linked && !state.error && state.at !== undefined && <small> · {ago(now, state.at)}</small>}
      </span>
      <span className="links">
        {state.linked && shows.map((page) => (
          <Link key={page} to={paths[page]}>
            {page} <ChevronRight size={14} />
          </Link>
        ))}
      </span>
      <p>
        {state.linked && state.error ? `${state.error} ` : ""}
        {reads}
      </p>
      {!state.linked && <Code>{JSON.stringify(example, null, 2)}</Code>}
    </div>
  );
}

const feed = (source: { at: number; error?: string } | null): ServiceLink["state"] =>
  source ? { linked: true, at: source.at, error: source.error } : { linked: false };

function Services() {
  const { sources, real } = useHub();
  const services: Array<ServiceLink> = [
    {
      name: "CLIProxyAPI",
      example: { router: { url: "https://proxy.example", keyFile: "/run/hub/router.token" } },
      reads: "The hub reads the model list and measures response time. Give it a model API key if the proxy needs one.",
      shows: ["Router"],
      state: sources.router ? feed(sources.router) : sources.traffic ? { linked: true } : { linked: false },
    },
    {
      name: "Turnstash",
      example: { turnstash: { url: "https://turnstash.example", tokenFile: "/run/hub/turnstash.token" } },
      reads: "The hub reads aggregated usage and session metadata, without titles or message content.",
      shows: ["Tokens", "Traces"],
      state: feed(sources.turnstash),
    },
    {
      name: "GitHub config repository",
      example: { github: { repo: "owner/config", branch: "main", tokenFile: "/run/hub/github.token" } },
      reads: "The hub compares each machine's agent files with the repository and opens a pull request for a change you approve.",
      shows: ["Agents"],
      state: { linked: !!real?.config },
    },
  ];
  return (
    <section>
      <h2>Linked services</h2>
      <p className="explain">
        Each section of the hub settings file links one service. The hub reads the paths on its own host. Restart the
        hub after a change.
      </p>
      {services.map((service) => (
        <LinkedService key={service.name} {...service} />
      ))}
    </section>
  );
}

export function Settings() {
  return (
    <>
      <div className="overview-columns settings">
        <ClientAccess />
        <Downloads />
      </div>
      <Services />
    </>
  );
}
