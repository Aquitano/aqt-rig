import { useEffect, useId, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { X } from "lucide-react";
import { mac, sectionOf, toggleSearch, useHub, useTheme, type Page } from "../hub";
import { Badge, Dialog } from "../ui";
import { Anvil, Clock, pageIcons, Moon, Plus, Refresh, Search, Send, Sun } from "../ui/icons";
import { closeListing, showJobs } from "./forge/forge";
import { modelViews } from "./services/models";
import { ago, standing } from "./shared";
import { jobStates } from "./words";

type Entry = { key: string; kind: "Machine" | "Action" | "View" | "Project" | "Job"; icon: ReactNode; label: string; note: string; tone?: string; go: () => void };

const most = 12;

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
function rank({ kind, label, note }: Entry, words: ReadonlyArray<string>) {
  const name = label.toLowerCase();
  const all = `${name} ${kind} ${note}`.toLowerCase();
  if (!words.every((word) => all.includes(word))) {
    return null;
  }
  const [first = ""] = words;
  return name.startsWith(first) ? 0 : name.includes(first) ? 1 : 2;
}

function useEntries(): Array<Entry> {
  const { open, devices, jobs, workload, sources, now, refresh, setJobId, setMachineId, setProject, setTraceId } = useHub();
  const [theme, setTheme] = useTheme();
  const views: Array<Page> = ["Overview", "Forge", "Telemetry", "Rig", "Disk", "Agents", ...modelViews(sources), "Machine access", "CLI", "Integrations", "Appearance"];
  const visit = (page: Page) => {
    setJobId(null);
    setMachineId(null);
    setProject(null);
    setTraceId(null);
    closeListing();
    open(page);
  };
  const light = theme === "light";
  return [
    ...devices.map((machine) => {
      const { label, tone } = standing(machine);
      return {
        key: `machine ${machine.name}`,
        icon: <Badge machine={machine} small />,
        label: machine.name,
        kind: "Machine" as const,
        note: label,
        tone,
        go: () => {
          setJobId(null);
          open(machine);
        },
      };
    }),
    ...(workload.recipes.length
      ? [{ key: "send", icon: <Send />, kind: "Action" as const, label: "Send job", note: "", go: () => open("Send job") }]
      : []),
    { key: "connect", icon: <Plus />, kind: "Action", label: "Connect machine or CLI", note: "", go: () => open("Connect") },
    { key: "refresh", icon: <Refresh />, kind: "Action", label: "Refresh readings", note: "", go: refresh },
    {
      key: "theme",
      icon: light ? <Moon /> : <Sun />,
      label: light ? "Use dark theme" : "Use light theme",
      kind: "Action",
      note: "",
      go: () => setTheme(light ? "dark" : "light"),
    },
    ...views.map((page) => {
      const Icon = pageIcons[page];
      const parent = sectionOf[page] === page ? "" : sectionOf[page];
      return { key: page, icon: <Icon />, kind: "View" as const, label: page, note: parent, go: () => visit(page) };
    }),
    ...workload.projects.map((project) => ({
      key: `project ${project.name}`,
      icon: <Anvil />,
      label: project.name,
      kind: "Project" as const,
      note: `${project.active} running, ${project.waiting} waiting`,
      go: () => {
        showJobs("All", false);
        visit("Forge");
        setProject(project.name);
      },
    })),
    ...jobs.map((job) => ({
      key: `job ${job.id}`,
      icon: <Clock />,
      label: `${job.project} · ${job.task}`,
      kind: "Job" as const,
      note: [jobStates[job.state].label, job.worker, ago(now, job.created), job.commit.slice(0, 8)].filter(Boolean).join(" · "),
      tone: jobStates[job.state].tone,
      go: () => {
        setMachineId(null);
        setJobId(job.id);
      },
    })),
  ];
}

/** Finds a view, machine, project, job or action by typing, and opens it with the keyboard alone. */
export function Palette({ close }: { close: () => void }) {
  const entries = useEntries();
  const id = useId();
  const list = useRef<HTMLUListElement>(null);
  const [query, setQuery] = useState("");
  const [at, setAt] = useState("");
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  const found = entries
    .flatMap((entry) => {
      const score = rank(entry, words);
      return score === null ? [] : [{ entry, score }];
    })
    .toSorted((a, b) => a.score - b.score)
    .slice(0, words.length ? most : entries.length)
    .map(({ entry }) => entry);
  // The fleet answers every few seconds and can move the entries, so the cursor stays with its entry.
  const current = Math.max(0, found.findIndex((entry) => entry.key === at));
  useEffect(() => {
    list.current?.children[current]?.scrollIntoView({ block: "nearest" });
  }, [current]);
  const choose = (entry?: Entry) => {
    if (entry) {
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
      setAt(found[next]?.key ?? "");
    } else if (event.key === "Enter" && !event.nativeEvent.isComposing) {
      event.preventDefault();
      choose(found[current]);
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
          aria-activedescendant={found.length ? `${id}${current}` : undefined}
          aria-label="Search views, machines, projects, jobs and actions"
          autoComplete="off"
          spellCheck={false}
          placeholder="Search machines, jobs, projects, views…"
          value={query}
          onChange={(event) => {
            setQuery(event.target.value);
            setAt("");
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
            data-group={!words.length && entry.kind !== found[i - 1]?.kind ? `${entry.kind}s` : undefined}
            onPointerMove={() => i !== current && setAt(entry.key)}
            onClick={() => choose(entry)}
          >
            {entry.icon}
            <span>{entry.label}</span>
            <small>
              {entry.tone && <i className={`dot ${entry.tone}`} />}
              {[words.length > 0 && entry.kind, entry.note].filter(Boolean).join(" · ")}
            </small>
          </li>
        ))}
      </ul>
      {!found.length && (
        <p role="status">
          Nothing matches “{query.trim()}”. Finished jobs older than the newest 30 are in Forge’s job queue.
        </p>
      )}
    </Dialog>
  );
}
