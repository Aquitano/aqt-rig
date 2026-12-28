import { useEffect, useId, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { useRouterState } from "@tanstack/react-router";
import { Check, Keyboard, Pause, Play, X } from "lucide-react";
import type { Finding } from "../../contract";
import { offline, type Device } from "../../domain/fleet";
import { act, dismiss, flipped, mac, offerOf, requests, sectionOf, toggleSearch, useDismissed, useHub, useTheme, type Page, type Search as Address } from "../hub";
import { groupBy, hasFailed, heldUp, offersAgain, pauseOf } from "../../domain/work";
import { Badge, Dialog } from "../ui";
import { Anvil, Clock, Messages, pageIcons, Moon, Plus, Refresh, Search, Send, Sun } from "../ui/icons";
import { sent, stateOf, stop } from "./forge/jobs";
import { cause, presentation } from "./findings";
import { useIssues } from "./issues";
import { withdrawn } from "./quick-view/machine";
import { modelViews } from "./services/models";
import { ago, standing } from "./shared";
import { holdOf, severities } from "./words";
import { about } from "../sidebar";

type Entry = { key: string; kind: "Problem" | "Machine" | "Action" | "View" | "Project" | "Job" | "Session"; icon: ReactNode; label: string; note: string; /** More words that find it. */ words?: string; tone?: string; /** Listed only for words that name it, because there is one for each machine or job. */ typed?: boolean; /** What a second Enter does, for an action that cannot be taken back. */ confirm?: string; warning?: string; /** The machine or the runs of a job it acts on. */ on?: ReadonlyArray<string>; /** An older run of a job, whose newest one says more. */ older?: boolean; go: () => void };

const most = 12;
const again = window.matchMedia("(pointer: coarse)").matches ? "Tap\u00a0again\u00a0to\u00a0confirm" : "Enter\u00a0again\u00a0to\u00a0confirm";

/** Opens and closes the search with Ctrl K, or ⌘ K on a Mac, where Ctrl K edits text. */
export function useSearchKey() {
  useEffect(() => {
    const press = (event: globalThis.KeyboardEvent) => {
      const held = mac ? event.metaKey && !event.ctrlKey : event.ctrlKey && !event.metaKey;
      if (held && !event.altKey && !event.shiftKey && event.key.toLowerCase() === "k") {
        event.preventDefault();
        if (!event.repeat) {
          toggleSearch();
        }
      }
    };
    window.addEventListener("keydown", press);
    return () => window.removeEventListener("keydown", press);
  }, []);
}

/** How well an entry answers the words typed: 0 is best, null is not at all. */
function rank({ kind, label, note, words: more = "", on, older }: Entry, words: ReadonlyArray<string>, open: ReadonlyArray<string | undefined>) {
  const name = label.toLowerCase();
  const all = `${name} ${kind} ${note} ${more}`.toLowerCase();
  if (!words.every((word) => all.includes(word))) {
    return null;
  }
  const [first = ""] = words;
  // A machine, project or view of that name comes before a problem of it.
  // A session is named after its project, and there are many of them, so they come last.
  const place = kind === "Session" ? 3 : name.startsWith(first) ? (kind === "Problem" ? 0.5 : 0) : name.includes(first) ? 1 : 2;
  // The newest run comes after the problem of a job, and the older ones after what can be done.
  if (kind === "Job" && place < 2) {
    return older ? 1.6 : Math.max(place, 0.6);
  }
  // Among actions, those on the open machine or job come first.
  return on ? place + (on.some((id) => open.includes(id)) ? 0.1 : 0.2) : place;
}

/** Words people look for that a view does not name itself. */
const alsoCalled: Partial<Record<Page, string>> = {
  Overview: "home dashboard problems attention status",
  Forge: "ci pipelines queue runs",
  Telemetry: "cpu memory ram gpu temperature load machines",
  Rig: "dotfiles sync conflict drift version upgrade",
  Disk: "storage full space",
  Agents: "claude codex mcp prompts",
  Tokens: "cost costs price prices spend spending money usage bill plan subscription",
  Traces: "history conversations chats cost",
  Router: "proxy api calls latency",
  "Machine access": "settings revoke token connect",
  CLI: "settings terminal download token",
  Integrations: "settings turnstash cliproxyapi github",
  Appearance: "settings theme dark light color",
};

const codeWords = ({ code }: Finding) => (code.startsWith("disk") ? `${code} full space storage` : code);

/** What a second Enter must confirm before a job goes to machines that take none now. */
function warnOf(job: { project: string; task: string; commit: string; pin: string | null }, workers: Parameters<typeof heldUp>[1]) {
  return heldUp(job, workers)
    ? {
        confirm: `Queue ${job.project} · ${job.task} at ${job.commit.slice(0, 8)} anyway?`,
        warning: `${job.pin ?? "Every machine that offers it"} is paused or away. The job waits, and is cancelled after a day.`,
      }
    : null;
}

function useEntries(): Array<Entry> {
  const { open, visit, findings, devices, jobs, workload, sources, now, refresh, reserve, submit, cancel, setJobId, setMachineId, setProject, setTraceId } = useHub();
  const [theme, setTheme] = useTheme();
  const views: Array<Page> = ["Overview", "Forge", "Telemetry", "Rig", "Disk", "Agents", ...modelViews(sources), "Machine access", "CLI", "Integrations", "Appearance"];
  const waiting = devices.flatMap((machine) =>
    Array.from(groupBy([...(machine.host.awaiting ?? []), ...machine.ignored], (offer) => offer.project), ([project, offers]) => ({
      machine,
      project,
      ignored: machine.ignored.some((offer) => offer.project === project),
      tasks: offers.map((offer) => offer.task).join(", "),
    })),
  );
  const show = (machine: Device) => {
    setJobId(null);
    open(machine);
  };
  const light = theme === "light";
  const issues = useIssues();
  const dismissed = useDismissed();
  return [
    ...issues.map(({ key, icon: Icon, who, label, message: text, severity, finding, go }) => ({
      key: `problem ${key}`,
      icon: <Icon />,
      label: `${who}: ${label}`,
      kind: "Problem" as const,
      note: text,
      words: `${severities[severity].label} ${finding ? codeWords(finding) : ""}`,
      tone: severities[severity].tone,
      typed: true,
      go: () => {
        setMachineId(null);
        setJobId(null);
        go();
      },
    })),
    // Overview lists a machine under its worst problem. Here each of the others is found by its own words.
    ...findings
      .filter((finding) => !issues.some((issue) => issue.finding === finding))
      .map((finding) => {
        const { icon: Icon, label } = presentation(finding);
        return {
          key: `finding ${finding.id} ${finding.code}`,
          icon: <Icon />,
          label: `${finding.id}: ${label}`,
          kind: "Problem" as const,
          note: cause(finding),
          words: `${severities[finding.severity].label} ${codeWords(finding)}`,
          tone: severities[finding.severity].tone,
          typed: true,
          go: () => {
            setJobId(null);
            setMachineId(finding.id);
          },
        };
      }),
    ...devices.map((machine) => {
      const { label, tone } = standing(machine);
      const hold = machine.slots && !offline(machine) ? holdOf({ machine, pause: pauseOf(machine) }) : null;
      return {
        key: `machine ${machine.name}`,
        icon: <Badge machine={machine} small />,
        label: machine.name,
        kind: "Machine" as const,
        note: hold ? `${label} · ${hold.label}${machine.host.reserved ? "" : ", resumes by itself"}` : label,
        words: `${machine.system} ${machine.host.reserved ? "paused" : ""}`,
        tone,
        go: () => show(machine),
      };
    }),
    ...(workload.recipes.length
      ? [{ key: "send", icon: <Send />, kind: "Action" as const, label: "Send job", note: "", go: () => open("Send job") }]
      : []),
    { key: "queue", icon: <Clock />, kind: "Action", label: "Open all jobs", note: "", go: () => visit("Forge", "All") },
    { key: "connect", icon: <Plus />, kind: "Action", label: "Connect machine or CLI", note: "", go: () => open("Connect") },
    { key: "refresh", icon: <Refresh />, kind: "Action", label: "Refresh readings", note: "", go: refresh },
    {
      key: "theme",
      icon: light ? <Moon /> : <Sun />,
      label: light ? "Use dark theme" : "Use light theme",
      words: "dark light mode",
      kind: "Action",
      note: "",
      go: () => setTheme(light ? "dark" : "light"),
    },
    { key: "shortcuts", icon: <Keyboard />, kind: "Action", label: "Help and keyboard shortcuts", note: "?", go: () => open("Shortcuts") },
    ...views.map((page) => {
      const Icon = pageIcons[page];
      const parent = sectionOf[page] === page ? "" : sectionOf[page];
      return { key: page, icon: <Icon />, kind: "View" as const, label: page, note: about[page] ?? parent, words: alsoCalled[page], go: () => visit(page) };
    }),
    ...workload.projects.map((project) => ({
      key: `project ${project.name}`,
      icon: <Anvil />,
      label: project.name,
      kind: "Project" as const,
      note: `${project.active} running, ${project.waiting} waiting`,
      go: () => {
        visit("Forge");
        setProject(project.name);
      },
    })),
    // Opens the machine, where the operator sees what the project offers before approving it.
    ...waiting.filter(({ ignored }) => !ignored).map(({ machine, project }) => ({
      key: `waiting ${project} ${machine.name}`,
      icon: <Anvil />,
      label: project,
      kind: "Project" as const,
      note: `Waits for approval on ${machine.name}`,
      tone: "amber",
      go: () => show(machine),
    })),
    ...jobs.map((job, i) => ({
      key: `job ${job.id}`,
      icon: <Clock />,
      label: `${job.project} · ${job.task}`,
      kind: "Job" as const,
      words: hasFailed(job) ? "failed" : undefined,
      note: [stateOf(job, jobs, dismissed).label, job.worker, ago(now, job.created), job.commit.slice(0, 8)].filter(Boolean).join(" · "),
      tone: stateOf(job, jobs, dismissed).tone,
      typed: i >= 30,
      older: jobs.findIndex((other) => other.project === job.project && other.task === job.task) < i,
      go: () => {
        setMachineId(null);
        setJobId(job.id);
      },
    })),
    ...(sources.traces?.data?.sessions ?? []).map((session) => ({
      key: `session ${session.id}`,
      icon: <Messages />,
      label: session.projectKey || session.id.slice(0, 10),
      kind: "Session" as const,
      note: [session.provider, session.gitBranch, ago(now, Date.parse(session.endedAt))].filter(Boolean).join(" · "),
      typed: true,
      go: () => {
        visit("Traces");
        setTraceId(session.id);
      },
    })),
    ...waiting.map(({ machine, project, tasks, ignored }) => ({
      key: `approve ${project} ${machine.name}`,
      icon: <Check size={16} />,
      label: `Approve ${project} on ${machine.name}`,
      kind: "Action" as const,
      on: [machine.name],
      note: `Lets it run ${tasks}`,
      confirm: `Let ${project} run on ${machine.name}?`,
      warning: "Argus does not know the commands.",
      typed: true,
      go: () =>
        act(
          async () => {
            await requests.approve({ id: machine.name, project, approved: true });
            dismiss(offerOf(machine.name, project), false);
            refresh();
            return `Approved ${project} on ${machine.name}`;
          },
          async () => {
            await requests.approve({ id: machine.name, project, approved: false });
            dismiss(offerOf(machine.name, project), ignored);
            refresh();
            return ignored ? `${project} is not approved on ${machine.name}` : `${project} waits for approval on ${machine.name} again`;
          },
          offerOf(machine.name, project),
        ),
    })),
    ...workload.recipes.map((recipe) => ({
      key: `send ${recipe.project} ${recipe.label} ${recipe.commit}`,
      icon: <Send />,
      kind: "Action" as const,
      label: `Send ${recipe.project} · ${recipe.label}`,
      note: `Commit ${recipe.commit.slice(0, 8)}, ${heldUp({ ...recipe, task: recipe.label, pin: null }, workload.workers) ? "but no machine that offers it takes jobs now" : "on any free machine"}`,
      ...warnOf({ ...recipe, task: recipe.label, pin: null }, workload.workers),
      typed: true,
      go: () => void sent(`${recipe.project} · ${recipe.label}`, submit(recipe), cancel),
    })),
    ...workload.workers.map(({ machine, pause }) => {
      const held = machine.host.reserved;
      return {
        key: `${held ? "resume" : "pause"} ${machine.name}`,
        icon: held ? <Play size={16} /> : <Pause size={16} />,
        label: `${held ? "Resume" : "Pause"} ${machine.name}`,
        kind: "Action" as const,
        on: [machine.name],
        note: held ? "" : pause ? "Already paused by itself. This keeps it paused" : "Running jobs finish first",
        typed: true,
        go: () => act(() => reserve(machine), () => reserve(flipped(machine)), machine.name),
      };
    }),
    ...jobs.filter((job, i) => job.finished === null || i < 60).flatMap((job) => {
      const name = `${job.project} · ${job.task}`;
      const common = {
        kind: "Action" as const,
        on: [job.id],
        note: [stateOf(job, jobs, dismissed).label, job.worker, ago(now, job.created), job.commit.slice(0, 8)].filter(Boolean).join(" · "),
        typed: true,
      };
      if (job.finished === null) {
        return job.state === "cancelling"
          ? []
          : [{ ...common, key: `cancel ${job.id}`, icon: <X size={16} />, label: `Cancel ${name}`, confirm: `Cancel ${name}${job.worker ? ` on ${job.worker}` : ""}?`, go: () => void stop(job.id, name, cancel) }];
      }
      // The dashboard cannot send a patch again.
      // The runs of one commit are listed once.
      const twins = jobs.filter((other) => other.finished !== null && !other.bytes && other.project === job.project && other.task === job.task && other.commit === job.commit && other.pin === job.pin);
      return job.bytes || twins[0] !== job || !offersAgain(job, devices)
        ? []
        : [
            {
              ...common,
              on: twins.map((twin) => twin.id),
              key: `again ${job.id}`,
              icon: <Refresh />,
              label: `Run ${name} again`,
              ...warnOf(job, workload.workers),
              go: () => void sent(name, submit({ project: job.project, label: job.task, commit: job.commit }, job.pin ?? undefined), cancel),
            },
          ];
    }),
    ...devices.flatMap((machine) =>
      (machine.host.approved ?? []).map((project) => ({
        key: `withdraw ${project} ${machine.name}`,
        icon: <X size={16} />,
        label: `Withdraw ${project} from ${machine.name}`,
        kind: "Action" as const,
        on: [machine.name],
        note: "It takes no more of its jobs",
        confirm: `Withdraw ${project} from ${machine.name}?`,
        warning: `Its jobs that wait for ${machine.name} alone are cancelled.`,
        typed: true,
        go: () =>
          act(
            async () => {
              await requests.approve({ id: machine.name, project, approved: false });
              dismiss(offerOf(machine.name, project));
              refresh();
              return withdrawn(machine.name, project);
            },
            async () => {
              await requests.approve({ id: machine.name, project, approved: true });
              dismiss(offerOf(machine.name, project), false);
              refresh();
              return `${machine.name} takes jobs of ${project} again. Cancelled ones stay cancelled`;
            },
            offerOf(machine.name, project),
          ),
      })),
    ),
  ];
}

const wordsOf = (query: string) => query.toLowerCase().split(/\s+/).filter(Boolean);

/** Whether Enter would run something although only a name was typed, not what to do. */
function surprises({ kind, typed, label }: Entry, words: ReadonlyArray<string>) {
  const own = wordsOf(label);
  // The verb can follow the name, but then it must be whole, as names have parts that could begin one.
  const isAsked = own[0]?.startsWith(words[0] ?? "") || [own[0], own.at(-1) === "again" ? "again" : ""].some((verb) => !!verb && words.includes(verb));
  return kind === "Action" && !!typed && !isAsked;
}

function matching(entries: ReadonlyArray<Entry>, query: string, open: ReadonlyArray<string | undefined>) {
  const words = wordsOf(query);
  const all = entries
    .flatMap((entry) => {
      const score = entry.typed && !words.length ? null : rank(entry, words, open);
      return score === null ? [] : [{ entry, score }];
    })
    .toSorted((a, b) => a.score - b.score)
    .map(({ entry }) => entry);
  if (!words.length) {
    return { found: all, more: 0, chosen: all[0]?.key };
  }
  // Enter takes what stands first, so that must open something or be the action that was typed. Else nothing is chosen.
  const first = all.find((entry) => !surprises(entry, words));
  if (first) {
    all.unshift(...all.splice(all.indexOf(first), 1));
  }
  // A project has many jobs and sessions, and they would leave no room for what one can do.
  const count = { Job: 0, Session: 0 };
  const found = all.filter(({ kind }) => (kind !== "Job" && kind !== "Session") || ++count[kind] <= 4).slice(0, most);
  return { found, more: all.length - found.length, chosen: first?.key };
}

/** Finds a view, machine, project, job or action by typing, and opens it with the keyboard alone. */
export function Palette({ close }: { close: () => void }) {
  const entries = useEntries();
  const { job, machine } = useRouterState({ select: ({ location }): Address => location.search });
  const id = useId();
  const list = useRef<HTMLUListElement>(null);
  const [query, setQuery] = useState("");
  const [at, setAt] = useState<string | undefined>(entries[0]?.key);
  // The entry that waits for its second Enter.
  const [asked, ask] = useState<string>();
  const words = wordsOf(query);
  const { found, more } = matching(entries, query, [job, machine]);
  // The fleet answers every few seconds and can move, add or drop entries. The cursor stays with the entry it was on, and
  // when that is gone nothing is chosen, so Enter never runs an action nobody read.
  const current = found.findIndex((entry) => entry.key === at);
  useEffect(() => {
    list.current?.children[current]?.scrollIntoView({ block: "nearest" });
  }, [current]);
  const choose = (entry?: Entry) => {
    if (entry?.confirm && asked !== entry.key) {
      setAt(entry.key);
      ask(entry.key);
    } else if (entry) {
      close();
      entry.go();
    }
  };
  const press = (event: KeyboardEvent) => {
    const last = found.length - 1;
    const next = {
      ArrowDown: current >= last ? 0 : current + 1,
      ArrowUp: current <= 0 ? last : current - 1,
    }[event.key];
    if (next !== undefined) {
      event.preventDefault();
      setAt(found[next]?.key);
      ask(undefined);
    } else if (event.key === "Enter" && !event.nativeEvent.isComposing) {
      event.preventDefault();
      // A held key is one press, and a confirmation needs two.
      if (!event.repeat) {
        choose(found[current]);
      }
    }
  };
  return (
    <Dialog className="palette" titleId={`${id}title`} close={close}>
      <h2 id={`${id}title`} className="tw:sr-only">
        Search Argus
      </h2>
      <div className="search">
        <Search size={16} />
        <input
          data-autofocus
          role="combobox"
          aria-expanded={found.length > 0}
          aria-controls={`${id}list`}
          aria-activedescendant={found[current] ? `${id}${current}` : undefined}
          aria-label="Search views, machines, projects, jobs and actions"
          autoComplete="off"
          spellCheck={false}
          placeholder="Search machines, jobs, projects, views…"
          value={query}
          onChange={(event) => {
            setQuery(event.target.value);
            setAt(matching(entries, event.target.value, [job, machine]).chosen);
            ask(undefined);
          }}
          onKeyDown={press}
        />
        <button type="button" onClick={close}>
          <kbd>esc</kbd>
          <span className="icon-btn">
            <X size={18} />
          </span>
          <span className="tw:sr-only">Close</span>
        </button>
      </div>
      <ul ref={list} id={`${id}list`} role="listbox" aria-label="Results">
        {found.map((entry, i) => (
          <li
            key={entry.key}
            id={`${id}${i}`}
            role="option"
            aria-selected={i === current}
            data-asked={asked === entry.key || undefined}
            data-long={entry.kind === "Problem" || undefined}
            data-group={!words.length && entry.kind !== found[i - 1]?.kind ? `${entry.kind}s` : undefined}
            onPointerMove={() => {
              // Enter must not run an action that only the mouse chose.
              if (i !== current && !surprises(entry, words)) {
                setAt(entry.key);
                ask(undefined);
              }
            }}
            onClick={(event) => event.detail < 2 && choose(entry)}
          >
            {entry.icon}
            <span className={asked === entry.key ? "amber" : undefined}>{asked === entry.key ? entry.confirm : entry.label}</span>
            <small>
              {entry.tone && <i className={`dot ${entry.tone}`} />}
              {asked === entry.key ? `${(entry.warning ?? entry.note).replace(/\.$/, "")} · ${again}` : [words.length > 0 && entry.kind, entry.note].filter(Boolean).join(" · ")}
            </small>
          </li>
        ))}
      </ul>
      {more > 0 && <p className="more">{more} more. Type another word to narrow it down.</p>}
      {!found.length && (
        <p role="status">
          Nothing matches “{query.trim()}”. The search knows problems, machines, projects, views, actions, and recent jobs and sessions. Older jobs are under All jobs in Forge.
        </p>
      )}
    </Dialog>
  );
}
