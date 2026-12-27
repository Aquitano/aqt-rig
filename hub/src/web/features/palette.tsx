import { useEffect, useId, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { paths, useHub, usePanel, useTheme, type Page } from "../hub";
import { Badge, Dialog } from "../ui";
import { Anvil, Clock, pageIcons, Moon, Plus, Refresh, Search, Send, Sun } from "../ui/icons";
import { showJobs } from "./forge/forge";
import { modelViews } from "./services/models";
import { ago, standing } from "./shared";
import { jobStates } from "./words";

type Entry = { key: string; icon: ReactNode; label: string; note: string; tone?: string; go: () => void };

const most = 12;

/** Opens the search with Ctrl K, or ⌘ K on a Mac, unless a form is open that a jump elsewhere would throw away. */
export function useSearchKey() {
  const [panel, setPanel] = usePanel();
  useEffect(() => {
    const press = (event: globalThis.KeyboardEvent) => {
      if (event.key.toLowerCase() !== "k" || !(event.metaKey || event.ctrlKey) || event.altKey || event.shiftKey) {
        return;
      }
      event.preventDefault();
      if (panel === null || panel === "Search") {
        setPanel(panel ? null : "Search");
      }
    };
    window.addEventListener("keydown", press);
    return () => window.removeEventListener("keydown", press);
  }, [panel, setPanel]);
}

/** How well an entry answers the words typed: 0 is best, null is not at all. */
function rank({ label, note }: Entry, words: ReadonlyArray<string>) {
  const name = label.toLowerCase();
  const all = `${name} ${note.toLowerCase()}`;
  if (!words.every((word) => all.includes(word))) {
    return null;
  }
  const [first = ""] = words;
  return name.startsWith(first) ? 0 : name.includes(first) ? 1 : 2;
}

function useEntries(): Array<Entry> {
  const { open, devices, jobs, workload, sources, now, refresh, setJobId, setMachineId, setProject } = useHub();
  const [theme, setTheme] = useTheme();
  const views: Array<Page> = ["Overview", "Forge", "Telemetry", "Rig", "Disk", "Agents", ...modelViews(sources), "Settings"];
  const visit = (page: Page) => {
    setJobId(null);
    setMachineId(null);
    open(page);
  };
  const light = theme === "light";
  return [
    ...views.map((page) => {
      const Icon = pageIcons[page];
      const parent = paths[page].split("/").length > 2 || page === "Telemetry" ? paths[page].split("/")[1] : "";
      return { key: page, icon: <Icon />, label: page, note: parent ? `View · ${parent}` : "View", go: () => visit(page) };
    }),
    ...devices.map((machine) => {
      const { label, tone } = standing(machine);
      return {
        key: `machine ${machine.name}`,
        icon: <Badge machine={machine} small />,
        label: machine.name,
        note: `Machine · ${label}`,
        tone,
        go: () => open(machine),
      };
    }),
    ...(workload.recipes.length
      ? [{ key: "send", icon: <Send />, label: "Send job", note: "Action", go: () => open("Send job") }]
      : []),
    { key: "connect", icon: <Plus />, label: "Connect machine or CLI", note: "Action", go: () => open("Connect") },
    { key: "refresh", icon: <Refresh />, label: "Refresh readings", note: "Action", go: refresh },
    {
      key: "theme",
      icon: light ? <Moon /> : <Sun />,
      label: light ? "Use dark theme" : "Use light theme",
      note: "Action",
      go: () => setTheme(light ? "dark" : "light"),
    },
    ...workload.projects.map((project) => ({
      key: `project ${project.name}`,
      icon: <Anvil />,
      label: project.name,
      note: `Project · ${project.active} running, ${project.waiting} waiting`,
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
      note: ["Job", jobStates[job.state].label, job.worker, ago(now, job.created), job.commit.slice(0, 8)].filter(Boolean).join(" · "),
      tone: jobStates[job.state].tone,
      go: () => setJobId(job.id),
    })),
  ];
}

/** Finds a view, machine, project, job or action by typing, and opens it with the keyboard alone. */
export function Palette({ close }: { close: () => void }) {
  const entries = useEntries();
  const id = useId();
  const list = useRef<HTMLUListElement>(null);
  const [query, setQuery] = useState("");
  const [at, setAt] = useState(0);
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  const found = entries
    .flatMap((entry) => {
      const score = rank(entry, words);
      return score === null ? [] : [{ entry, score }];
    })
    .toSorted((a, b) => a.score - b.score)
    .slice(0, words.length ? most : entries.length)
    .map(({ entry }) => entry);
  // The fleet answers every few seconds and can shorten the list under the cursor.
  const current = Math.min(at, found.length - 1);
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
      setAt(next);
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
      <label className="search">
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
            setAt(0);
          }}
          onKeyDown={press}
        />
        <kbd>esc</kbd>
      </label>
      <ul ref={list} id={`${id}list`} role="listbox" aria-label="Results">
        {found.map((entry, i) => (
          <li
            key={entry.key}
            id={`${id}${i}`}
            role="option"
            aria-selected={i === current}
            onPointerMove={() => i !== current && setAt(i)}
            onClick={() => choose(entry)}
          >
            {entry.icon}
            <span>{entry.label}</span>
            <small>
              {entry.tone && <i className={`dot ${entry.tone}`} />}
              {entry.note}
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
