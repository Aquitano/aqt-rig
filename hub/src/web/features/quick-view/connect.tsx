import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { useMutation } from "@tanstack/react-query";
import { Check, ChevronDown, CircleCheck, CircleDashed } from "lucide-react";
import type { BadgeChoice, ClientRef, Finding, Registration } from "../../../contract";
import { reportState, type ReportState } from "../../../domain/fleet";
import { autoBadge, rigId } from "../../../domain/identity";
import { message, queryClient, requests, say, useHub } from "../../hub";
import { presentation } from "../findings";
import { ago, GuideLink, reportLine } from "../shared";
import { reportStates, type Tone } from "../words";
import { Copy, Download, Monitor } from "../../ui/icons";
import { BadgeChooser, Code, download, Glyph, Modal, Tabs } from "../../ui";

const roles = ["Machine", "CLI"] as const;
type Role = (typeof roles)[number];
const setups = ["Rig module", "Manual"] as const;

function Step({
  title,
  optional = false,
  tone,
  state,
  children,
}: {
  title: string;
  optional?: boolean;
  tone: Tone;
  state: string;
  children?: ReactNode;
}) {
  return (
    <li className="tw:border-t tw:border-line tw:pt-3">
      <div className="tw:mb-2 tw:flex tw:flex-wrap tw:items-center tw:justify-between tw:gap-x-3 tw:gap-y-1">
        <h3 className="tw:m-0">
          {title}
          {optional && <small className="tw:ml-2 tw:font-normal">Optional</small>}
        </h3>
        <span role="status" className={`inline tw:text-(length:--fs-s) ${tone}`}>
          {tone === "green" ? <CircleCheck size={15} /> : <CircleDashed size={15} />}
          {state}
        </span>
      </div>
      {children}
    </li>
  );
}

function ReportWarning({ report, id, findings }: { report: ReportState; id: string; findings: ReadonlyArray<Finding> }) {
  switch (report.kind) {
    case "none":
    case "accepted":
      return null;
    case "stale":
    case "failed": {
      const cause =
        report.kind === "stale"
          ? `No report for three sync intervals. Check that the timer still runs on ${id}.`
          : `Rig could not collect its status on ${id}. Run this there to see why.`;
      return (
        <>
          <p>{cause}</p>
          <Code>aqt-rig status --json</Code>
        </>
      );
    }
    case "rejected": {
      const advice = findings.find((f) => f.source === "hub" && f.code === "report-rejected");
      return (
        advice && (
          <>
            <p className="amber tw:mb-1">{presentation(advice).label}</p>
            <p>{advice.message}</p>
            {advice.guide && <GuideLink href={advice.guide} />}
            {advice.check && <Code>{advice.check}</Code>}
          </>
        )
      );
    }
  }
}

function KeepOrDiscard({
  id,
  used,
  busy,
  error,
  stay,
  discard,
}: {
  id: string;
  used: boolean;
  busy: boolean;
  error: string;
  stay: () => void;
  discard: () => void;
}) {
  const keep = useRef<HTMLButtonElement>(null);
  useEffect(() => keep.current?.focus(), []);
  return (
    <div role="alert" className="tw:mt-5 tw:border-t tw:border-line tw:pt-3">
      <p className="tw:text-amber">
        This token has not been saved, and the hub cannot show it again.{" "}
        {used ? `${id} already answers with a newer token, so it stays connected.` : `Discarding it also removes ${id} from the hub.`}
      </p>
      {error && <p role="alert">{error}</p>}
      <div className="actions tw:mt-0">
        <button type="button" className="action" aria-disabled={busy} onClick={() => !busy && discard()}>
          {busy ? "Discarding" : "Discard token"}
        </button>
        <button type="button" className="action primary" ref={keep} aria-disabled={busy} onClick={() => !busy && stay()}>
          Keep open
        </button>
      </div>
    </div>
  );
}

function Issued({
  client,
  saved,
  onSaved,
  leaving,
  stay,
  requestClose,
  close,
}: {
  client: ClientRef & { token: string };
  saved: boolean;
  onSaved: () => void;
  leaving: boolean;
  stay: () => void;
  requestClose: () => void;
  close: () => void;
}) {
  const { real, now, refresh } = useHub();
  const [copy, setCopy] = useState<"ready" | "copied" | "blocked">("ready");
  const [setup, setSetup] = useState<(typeof setups)[number]>("Rig module");
  const heading = useRef<HTMLHeadingElement>(null);
  const done = useRef<HTMLButtonElement>(null);
  const { id, kind, token } = client;
  const worker = kind === "worker";
  const managed = worker && setup === "Rig module";
  const config = JSON.stringify({ url: location.origin, tokenFile: `${kind}.token` }, null, 2);
  const host = real?.hosts.find((h) => h.id === id);
  const report: ReportState = host ? reportState(host, now) : { kind: "none" };
  const offers = host?.info?.offers.length ?? 0;
  // Revoking clears when a machine was last heard, and this token never left the dialog. A machine that has answered since
  // holds a token somebody issued for the same ID later.
  const used = worker && !saved && !!host?.seen;
  const discard = useMutation({
    mutationFn: async () => {
      // Asked anew, because the last poll can be older than another token for this ID.
      const isReplaced = worker && !saved && (await requests.fleet()).hosts.some((h) => h.id === id && h.seen);
      if (!isReplaced) {
        await requests.revoke({ id, kind });
        // Said only once the page knows, so no list still shows it.
        await queryClient.invalidateQueries({ queryKey: ["fleet"] });
      }
      return isReplaced;
    },
    onSuccess: (isReplaced) => {
      refresh();
      close();
      say(isReplaced ? `${id} keeps its newer token` : `Discarded the token of ${id}`);
    },
  });

  useEffect(() => heading.current?.focus(), []);

  return (
    <>
      <h3 ref={heading} tabIndex={-1} className="tw:outline-none">
        {id} · {worker ? "machine" : "CLI"} token created
      </h3>
      <p>
        Save the token in a private folder outside your repositories. The hub keeps only its hash and cannot show it again.
      </p>
      {worker && <div className="tw:mb-3"><Tabs choices={setups} value={setup} onChange={setSetup} label="Machine setup" /></div>}
      <div className="tw:flex tw:flex-wrap tw:gap-1.5">
        <button
          type="button"
          className="action primary tw:p-[7px] tw:text-(length:--fs-s)"
          disabled={discard.isPending}
          onClick={() => {
            download(`${kind}.token`, token + "\n");
            onSaved();
          }}
        >
          <Download size={15} />
          Download {kind}.token
        </button>
        {navigator.clipboard && (
          <button
            type="button"
            className="action tw:p-[7px] tw:text-(length:--fs-s)"
            disabled={discard.isPending}
            onClick={() =>
              void navigator.clipboard.writeText(token).then(
                () => {
                  setCopy("copied");
                  onSaved();
                },
                () => setCopy("blocked"),
              )
            }
          >
            {copy === "copied" ? <Check size={15} /> : <Copy size={15} />}
            {copy === "copied" ? "Copied" : "Copy token"}
          </button>
        )}
        {!managed && (
          <>
            <button
              type="button"
              className="action tw:p-[7px] tw:text-(length:--fs-s)"
              onClick={() => download(`${kind}.json`, config + "\n")}
            >
              <Download size={15} />
              Download {kind}.json
            </button>
            {!worker && (
              <a className="action tw:p-[7px] tw:text-(length:--fs-s)" href="/rig-hub.cjs" download>
                <Download size={15} />
                Argus CLI
              </a>
            )}
          </>
        )}
      </div>
      <small role="status" className={`tw:mt-2 tw:mb-4 tw:block ${saved ? "" : "tw:text-amber"}`}>
        {!managed && (
          <span className="tw:mb-2 tw:block tw:text-muted">
            {kind}.json says where the hub is and reads {kind}.token beside it.{!worker && " The CLI is one file, rig-hub.cjs."}
          </span>
        )}
        {saved
          ? "Token saved."
          : copy === "blocked"
            ? `The browser blocked the copy. Download ${kind}.token instead.`
            : "Token not saved yet."}
      </small>
      {worker ? (
        <ol className="tw:m-0 tw:list-none tw:p-0">
          <Step
            title={managed ? "Enable the worker in your config repo" : "Start the worker"}
            tone={host?.seen ? "green" : "muted"}
            state={host?.seen ? `Last heartbeat ${ago(now, host.seen)}` : "Waiting for first heartbeat"}
          >
            {managed ? (
              <>
                <Code className="tw:mt-0">aqt-rig --repo . module add argus</Code>
                <p>Run once from the folder containing rig.yaml. Import the module in rig.ts.</p>
                <Code>{'import { argus } from "./lib/argus/index.ts";'}</Code>
                <p>Call it inside the chosen profile and commit the changes.</p>
                <Code>{`argus(m, { url: "${location.origin}" });`}</Code>
              </>
            ) : (
              <>
                <p>
                  Download the worker for your OS and architecture from{" "}
                  <a className="blue" href="https://github.com/Aquitano/aqt-rig/releases/latest" target="_blank" rel="noreferrer">
                    Rig releases
                  </a>
                  . Check its SHA-256 against{" "}
                  <a className="blue" href="https://github.com/Aquitano/aqt-rig/releases/latest/download/argus-checksums.txt" target="_blank" rel="noreferrer">
                    argus-checksums.txt
                  </a>
                  . Put it on your PATH as <code>argus-worker.exe</code> on Windows. On Linux and macOS, name it <code>argus-worker</code> and give it execute permission.
                </p>
                <p>Run it from the folder containing worker.json and worker.token.</p>
                <Code>argus-worker --config worker.json run</Code>
              </>
            )}
            {location.protocol !== "https:" && (
              <p>For a remote machine, use the private HTTPS address it can reach in place of {location.origin}.</p>
            )}
          </Step>
          <Step
            optional={!managed}
            title={managed ? "Enroll this machine" : "Rig reports"}
            tone={report.kind === "accepted" ? "green" : reportStates[report.kind].tone}
            state={reportLine(report, now)}
          >
            <ReportWarning report={report} id={id} findings={host?.findings ?? []} />
            <p>
              {managed
                ? "Add these flags to your usual init command. Rig installs the worker and both use the same local token file."
                : "To send reports too, add these flags to your usual init command."}
            </p>
            <Code>
              {`aqt-rig init --id ${id} --report-url ${location.origin}/api/worker/report --report-token-file worker.token`}
            </Code>
          </Step>
          <Step
            optional
            title="Forge jobs"
            tone={offers > 0 ? "green" : "muted"}
            state={offers ? `${offers} named ${offers === 1 ? "job" : "jobs"} offered` : "Telemetry only"}
          >
            <p className="tw:mb-0">
              The worker starts with telemetry only. Add projects and named jobs to {managed ? "the argus() call" : "worker.json"} to accept work.
            </p>
          </Step>
        </ol>
      ) : (
        <>
          <h3>Run with Node 26</h3>
          <Code>node rig-hub.cjs -c submitter.json offers --json</Code>
        </>
      )}
      {leaving ? (
        <KeepOrDiscard
          id={id}
          used={used}
          busy={discard.isPending}
          error={discard.isError ? message(discard.error) : ""}
          stay={() => {
            stay();
            // The button returns with the next paint. Without this, focus would fall out of the dialog's content.
            requestAnimationFrame(() => done.current?.focus());
          }}
          discard={discard.mutate}
        />
      ) : (
        <div className="actions">
          <button type="button" className="action" ref={done} onClick={requestClose}>
            Done
          </button>
        </div>
      )}
    </>
  );
}

function Enroll({
  role,
  cancel,
  busy,
  error,
  create,
  amend,
}: {
  role: Role;
  cancel: () => void;
  busy: boolean;
  error: string;
  create: (request: Registration) => void;
  /** The form changed, so the last refusal no longer describes it. */
  amend: () => void;
}) {
  const [mode, setMode] = useState<Role>(role);
  const [id, setId] = useState("");
  const [badge, setBadge] = useState<BadgeChoice | null>(null);
  const [choosing, setChoosing] = useState(false);
  const [refused, setRefused] = useState(false);
  const hint = useId();
  const chooser = useId();
  const worker = mode === "Machine";
  const kind = worker ? "worker" : "submitter";
  const valid = rigId.test(id);
  const wrong = !valid && (!!id || refused);
  const rule = "Use 1 to 64 letters, digits, dots, underscores or hyphens.";
  return (
    <form
      noValidate
      onSubmit={(event) => {
        event.preventDefault();
        if (!valid) {
          setRefused(true);
          event.currentTarget.querySelector("input")?.focus();
        } else if (!busy) {
          create({ id, kind, ...(worker && badge && { badge }) });
        }
      }}
    >
      <Tabs
        choices={roles}
        value={mode}
        onChange={(next) => {
          setMode(next);
          setRefused(false);
          amend();
        }}
        label="Client role"
        disabled={busy}
      />
      <p className="explain">
        {worker
          ? "The token lets the machine send its readings and Rig reports. Running jobs on it is optional."
          : "A CLI token can view, send and cancel jobs on your fleet. Give each computer or agent its own."}
      </p>
      <label className="field tw:mb-2">
        {worker ? "Machine ID" : "Name"}
        <span className="tw:flex tw:items-center tw:gap-2.5">
          {worker &&
            (valid ? <Glyph choice={badge ?? autoBadge(id)} /> : <span aria-hidden="true" className="badge pending"><Monitor size={18} /></span>)}
          <input
            data-autofocus
            className="tw:flex-1"
            required
            readOnly={busy}
            placeholder={worker ? "macbook-pro" : "local-cli"}
            value={id}
            onChange={(event) => {
              setId(event.target.value);
              amend();
            }}
            pattern={rigId.source}
            title={rule}
            maxLength={64}
            autoComplete="off"
            autoCapitalize="none"
            spellCheck={false}
            aria-describedby={hint}
          />
        </span>
      </label>
      <small id={hint} className={`tw:mb-3 tw:block ${wrong ? "tw:text-amber" : ""}`}>
        {wrong
          ? rule
          : worker
            ? "Must match the machine's Rig ID: machine.id in aqt-rig status --json."
            : "Names this token under Settings › CLI."}
      </small>
      {worker && (
        <>
          <button
            type="button"
            className="tw:flex tw:w-full tw:items-center tw:gap-2 tw:border-t tw:border-line tw:py-2.5 tw:text-(length:--fs) tw:-outline-offset-2"
            aria-expanded={choosing}
            aria-controls={chooser}
            onClick={() => setChoosing(!choosing)}
          >
            Icon and color
            <small>{badge ? "Chosen" : "Auto"}</small>
            <ChevronDown size={15} className={`tw:ml-auto tw:text-muted ${choosing ? "tw:rotate-180" : ""}`} />
          </button>
          {choosing && (
            <div id={chooser}>
              <BadgeChooser auto={autoBadge(id)} value={badge} onChange={setBadge} disabled={busy} />
            </div>
          )}
        </>
      )}
      {error && <p role="alert">{error}</p>}
      {/* Never disabled, so focus is still on it when the hub refuses the request. */}
      <div className="actions tw:sticky tw:bottom-0 tw:-mx-4 tw:-mb-4 tw:mt-0 tw:border-t tw:border-line tw:bg-surface tw:p-4 tw:md:-mx-6 tw:md:-mb-6 tw:md:px-6 tw:md:pb-6">
        <button type="button" className="action" onClick={cancel}>
          Cancel
        </button>
        <button type="submit" aria-disabled={busy} className={`action primary ${busy ? "tw:opacity-60" : ""}`}>
          {busy ? "Creating token" : `Create ${worker ? "machine" : "CLI"} token`}
        </button>
      </div>
    </form>
  );
}

export function ConnectModal({ role = "Machine", close }: { role?: Role; close: () => void }) {
  const { refresh } = useHub();
  const issue = useMutation({ mutationFn: requests.issueClient, onSuccess: refresh });
  const [saved, setSaved] = useState(false);
  const [leaving, setLeaving] = useState(false);
  const unsaved = issue.isSuccess && !saved;
  // The dialog stays open from the moment a request leaves until its token is saved or knowingly discarded.
  const held = issue.isPending || unsaved;
  const requestClose = () => {
    if (issue.isPending) {
      return;
    }
    if (unsaved) {
      setLeaving(true);
    } else {
      close();
    }
  };
  useEffect(() => {
    if (!held) {
      return;
    }
    const warn = (event: BeforeUnloadEvent) => event.preventDefault();
    addEventListener("beforeunload", warn);
    return () => removeEventListener("beforeunload", warn);
  }, [held]);
  return (
    <Modal title="Connect a machine or CLI" close={requestClose}>
      {issue.isSuccess ? (
        <Issued
          client={{ ...issue.data, kind: issue.variables.kind }}
          saved={saved}
          onSaved={() => setSaved(true)}
          leaving={leaving && unsaved}
          stay={() => setLeaving(false)}
          requestClose={requestClose}
          close={close}
        />
      ) : (
        <Enroll
          role={role}
          cancel={requestClose}
          busy={issue.isPending}
          error={issue.isError ? message(issue.error) : ""}
          create={issue.mutate}
          amend={issue.reset}
        />
      )}
    </Modal>
  );
}
