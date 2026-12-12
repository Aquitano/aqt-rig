import { useState } from "react";
import { Bot, Download, Layers, LayoutGrid, Plus, Settings2 } from "lucide-react";
import { age, capacity, osName, status, type Device } from "./fleet";
import { api, live, message, useHub, type Panel } from "./hub";
import { Traffic } from "./chart";
import { Badge, Detail, download, LinkRow, Modal, Tabs } from "./ui";
import skill from "./skills/rig-hub/SKILL.md?raw";

function Machine({ m }: { m: Device }) {
  const { findings, workload, reserve } = useHub();
  const [error, setError] = useState("");
  const worker = workload.workers.find((w) => w.machine.name === m.name);
  const s = status(m.host);
  const manual = m.host?.reserved ?? m.reserved;
  return (
    <>
      <div className="inline machine-intro">
        <Badge machine={m} />
        <div>
          <strong>{m.system}</strong>
          <br />
          <small>
            {m.chip}
            {m.cores > 0 && ` · ${m.cores} cores · ${capacity(m.memory)} RAM`}
          </small>
        </div>
      </div>
      {findings
        .filter((f) => f.id === m.name)
        .map((f, i) => (
          <div key={i}>
            <h3 className="amber">{f.issue}</h3>
            <p>{f.cause}</p>
            {f.check && <pre>{f.check}</pre>}
          </div>
        ))}
      <Detail name="Profile">
        {m.profile} · {osName[m.os]} {m.arch}
      </Detail>
      <Detail name="Rig version">
        {m.version}
        {s?.machine.aqt_rig_pin && ` · ${s.machine.aqt_rig_pin_verdict} ${s.machine.aqt_rig_pin}`}
      </Detail>
      {s && (
        <Detail name="Config">
          {s.repo.branch || "Detached"} · {s.repo.unpushed} ahead · {s.repo.behind} behind
        </Detail>
      )}
      <Detail name="Last sync">
        {m.sync} · {age(m.syncMinutes * 60)}
      </Detail>
      <Detail name="Apply">
        {s && `${s.apply.state} · `}
        {m.revision}
      </Detail>
      {m.host?.info?.configHead && (
        <Detail name="Config checkout">
          <code>{m.host.info.configHead.slice(0, 10)}</code>
        </Detail>
      )}
      <Detail name="Timer">{m.timer}</Detail>
      <Detail name="Last upgrade">{m.upgrade}</Detail>
      {m.total > 0 && (
        <Detail name={m.volume}>
          {capacity(m.free)} free of {capacity(m.total)}
        </Detail>
      )}
      {worker && (
        <>
          <Detail name="Forge">
            {worker.state} · {worker.assigned.length} / {m.slots} slots
          </Detail>
          {m.host?.info?.offers.map((o) => (
            <Detail key={o.project + "/" + o.task} name={o.project}>
              {o.task} · {o.head.slice(0, 8)} · {o.timeout}s limit
            </Detail>
          ))}
          <div className="actions">
            <button
              className="action"
              onClick={() => {
                setError("");
                void reserve(m).catch((e) => setError(message(e)));
              }}
            >
              {manual ? "Release worker" : "Reserve worker"}
            </button>
          </div>
          {error && <p role="alert">{error}</p>}
          <p>
            {manual
              ? "New jobs wait until you release this worker."
              : "Reserving a worker lets its current jobs finish."}
          </p>
        </>
      )}
      {s && (
        <>
          {s.files.differ?.map((f) => (
            <Detail key={f.path} name={f.path}>
              {f.difference}
            </Detail>
          ))}
          {s.waiting.files?.map((f) => (
            <Detail key={f.path} name={f.path}>
              {f.why}
            </Detail>
          ))}
          {s.extensions.failed?.map((f) => (
            <Detail key={f.name} name={f.name}>
              {f.error}
            </Detail>
          ))}
          {s.upgrade.managers?.map((g) => (
            <Detail key={g.manager} name={g.manager}>
              {g.message || g.outcome}
            </Detail>
          ))}
        </>
      )}
      {m.total > 0 && <Traffic choices={[m]} />}
      {m.host?.report && (
        <>
          <details>
            <summary>Rig history ({m.host.history.length})</summary>
            {m.host.history.map((entry, i) => (
              <Detail key={i} name={new Date(entry.at).toLocaleString()}>
                {entry.event} · {entry.source} · {entry.verdict}
                <br />
                {entry.summary}
              </Detail>
            ))}
          </details>
          <details>
            <summary>Latest rig report</summary>
            <pre>{JSON.stringify(m.host.report, null, 2)}</pre>
          </details>
        </>
      )}
    </>
  );
}

export function Credentials({ id, kind }: { id: string; kind: "worker" | "submitter" }) {
  const { refresh } = useHub();
  const [confirm, setConfirm] = useState(false);
  const [error, setError] = useState("");
  return (
    <div className="detail">
      <strong>{id}</strong>
      <span className="inline">
        {error && <span role="alert">{error}</span>}
        {confirm && <button onClick={() => setConfirm(false)}>Keep</button>}
        <button
          className={confirm ? "amber" : ""}
          onClick={async () => {
            if (!confirm) return setConfirm(true);
            try {
              await api("revoke", { id, kind });
              refresh();
            } catch (e) {
              setError(message(e));
            }
          }}
        >
          {confirm ? "Confirm revocation" : "Revoke"}
        </button>
      </span>
    </div>
  );
}

function Connect({ close }: { close: () => void }) {
  const { refresh } = useHub();
  const [mode, setMode] = useState<"Worker" | "Submitter">("Worker");
  const [id, setId] = useState("");
  const [token, setToken] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const worker = mode === "Worker";
  const kind = mode.toLowerCase();
  const config = JSON.stringify({ url: location.origin, tokenFile: `${kind}.token` }, null, 2);
  if (token)
    return (
      <>
        <h3>
          {id} · {mode}
        </h3>
        <p>
          Save the token now. The hub only keeps its hash. Keep these files together in a private folder outside your
          repositories.
        </p>
        <div className="files">
          <button className="action primary" onClick={() => download(`${kind}.token`, token + "\n")}>
            <Download size={15} />
            {kind}.token
          </button>
          <button className="action" onClick={() => download(`${kind}.json`, config + "\n")}>
            <Download size={15} />
            {kind}.json
          </button>
          <a className="action" href="/rig-hub.cjs" download>
            <Download size={15} />
            rig-hub.cjs
          </a>
        </div>
        <h3>Run with Node 26</h3>
        <pre>
          node rig-hub.cjs -c {kind}.json {worker ? "worker" : "offers --json"}
        </pre>
        {worker && (
          <>
            <p>
              The collector starts with telemetry only. Add projects and jobs in worker.json to accept work. For a
              remote machine, set the URL to the private HTTPS address it can reach.
            </p>
            <h3>Optional rig reporting</h3>
            <p>On a configured machine, use these flags on the next rig initialization.</p>
            <pre>
              aqt-rig init --id {id} --report-url {location.origin}/api/report --report-token-file worker.token
            </pre>
          </>
        )}
        <div className="actions">
          <button className="action" onClick={close}>
            Done
          </button>
        </div>
      </>
    );
  return (
    <form
      onSubmit={async (e) => {
        e.preventDefault();
        setBusy(true);
        setError("");
        try {
          const result = await api<{ token: string }>("clients", { id, kind });
          setToken(result.token);
          refresh();
        } catch (err) {
          setError(message(err));
        } finally {
          setBusy(false);
        }
      }}
    >
      <Tabs choices={["Worker", "Submitter"]} value={mode} onChange={setMode} label="Client role" />
      <p className="explain">
        {worker
          ? "Workers send telemetry and rig reports. Each one can opt into named jobs."
          : "A submitter can view, queue and cancel jobs on your fleet. Give each trusted CLI a separate token."}
      </p>
      <label className="field">
        {worker ? "Machine ID" : "Submitter ID"}
        <input
          required
          disabled={busy}
          placeholder={worker ? "macbook-pro" : "local-cli"}
          value={id}
          onChange={(e) => setId(e.target.value)}
          pattern="[A-Za-z0-9_\-][A-Za-z0-9._\-]{0,63}"
          maxLength={64}
          autoComplete="off"
        />
      </label>
      {error && <p role="alert">{error}</p>}
      <div className="actions">
        <button disabled={busy} className="action primary">
          Create {kind} token
        </button>
      </div>
    </form>
  );
}

function Guide() {
  const { open } = useHub();
  return (
    <>
      <p>
        {live
          ? "The hub refreshes machine data every five seconds. Workers connect outbound. Only the operator can enroll or revoke a client."
          : "This sample uses two Linux servers, two MacBooks and a Windows desktop. Jobs run in this tab. The editor can export a Git patch. Reload to reset the sample."}
      </p>
      {live && (
        <LinkRow icon={Plus} onClick={() => open("Connect")}>
          Connect a machine or CLI
        </LinkRow>
      )}
      <LinkRow icon={LayoutGrid} onClick={() => open("Overview")}>
        Overview · Inspect fleet health
      </LinkRow>
      <LinkRow icon={Layers} onClick={() => open("Forge")}>
        Forge · Send a job
      </LinkRow>
      <LinkRow icon={Bot} onClick={() => open("Agents")}>
        Agents · Review a config change
      </LinkRow>
      <LinkRow icon={Settings2} onClick={() => open("Maintenance")}>
        Maintenance · Review reports and access
      </LinkRow>
      <div className="actions">
        {live && (
          <a className="action" href="/demo" target="_blank" rel="noreferrer">
            Sample fleet
          </a>
        )}
        <button className="action" onClick={() => download("SKILL.md", skill)}>
          <Download size={15} />
          Agent skill
        </button>
        {live && (
          <a className="action" download href="/rig-hub.cjs">
            <Download size={15} />
            CLI
          </a>
        )}
      </div>
    </>
  );
}

export function QuickView({ view, close }: { view: Panel; close: () => void }) {
  const { devices } = useHub();
  const title = typeof view === "object" ? view.name : view === "Guide" ? "Rig Hub" : "Connect a client";
  return (
    <Modal key={title} title={title} close={close}>
      {typeof view === "object" ? (
        <Machine m={devices.find((m) => m.name === view.name) ?? view} />
      ) : view === "Connect" ? (
        <Connect close={close} />
      ) : (
        <Guide />
      )}
    </Modal>
  );
}
