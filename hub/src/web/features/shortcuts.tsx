import { useEffect } from "react";
import type { Sources } from "../../contract";
import { mac, sectionOf, setPanel, useHub, type Page } from "../hub";
import { beside, Modal, returnTo } from "../ui";
import { modelViews } from "./services/models";

/** The key that follows G to go to a view. */
const goes = new Map<string, Page>([
  ["o", "Overview"],
  ["f", "Forge"],
  ["t", "Telemetry"],
  ["r", "Rig"],
  ["d", "Disk"],
  ["a", "Agents"],
  ["u", "Router"],
  ["k", "Tokens"],
  ["c", "Traces"],
  ["s", "Machine access"],
]);

/** Everything in a view or panel that stands for one thing and opens it. */
const stops = ".row td:first-child button, .issue, .fleet-cards button, .run, .services button";

const listIn = (scope: Element) => [...scope.querySelectorAll<HTMLElement>(stops)].filter((stop) => stop.checkVisibility());

// The row or card a panel was opened from: the list it is in, its place there and the view.
let opener: { stop: Element; list: Element; at: number; view: string } | null = null;

const content = () => document.getElementById("content") ?? document.body;
const view = () => location.hash.split("?", 1)[0];

function remember(event: MouseEvent) {
  const path = event.composedPath();
  const stop = listIn(document.body).find((one) => path.includes(one.closest("tr") ?? one));
  if (stop) {
    const list = stop.closest("tbody, section, dialog") ?? content();
    const entries = panelsIn(list);
    const at = entries.indexOf(stop);
    opener = { stop, list, at, view: view() };
    beside([entries[at + 1], entries[at - 1]].filter(Boolean));
  }
}

/** The entries of a list that open a panel. The others lead to another view. */
const panelsIn = (list: Element) => listIn(list).filter((stop) => !stop.dataset.leaves);

/** Opens the next entry of the list under a panel in place of the one it shows. */
function follow(by: 1 | -1, close: () => void) {
  if (!opener?.list.isConnected || opener.view !== view()) {
    return;
  }
  const list = panelsIn(opener.list);
  const now = list.findIndex((stop) => opener?.stop.contains(stop));
  // Opening a failed job takes its row away, and the one after it then has its place.
  const next = list[now < 0 ? opener.at + Math.min(by, 0) : now + by];
  if (next) {
    close();
    returnTo(next);
    next.click();
  }
}

function step(scope: Element, by: 1 | -1) {
  const list = listIn(scope);
  const row = document.activeElement?.closest("tr");
  const at = list.findIndex((stop) => stop === document.activeElement || (!!row && row.contains(stop)));
  list[at < 0 ? 0 : Math.max(0, Math.min(list.length - 1, at + by))]?.focus();
}

// When G was pressed, in the time of keyboard events.
let going = -Infinity;

/** G and a letter goes to a view, J and K walk through a list, and ? shows this list. None of them works while typing. */
export function useShortcuts() {
  const { visit, sources, setJobId, setMachineId } = useHub();
  useEffect(() => {
    const press = (event: KeyboardEvent) => {
      const over = [...document.querySelectorAll("dialog[open]")].at(-1);
      if (event.ctrlKey || event.metaKey || event.altKey || document.activeElement?.matches("input:not([type=radio], [type=checkbox]), select, textarea") || (over && !over.matches(".sheet"))) {
        return;
      }
      const key = event.key.toLowerCase();
      const page = event.timeStamp - going < 1500 ? goes.get(key) : undefined;
      going = -Infinity;
      if (page) {
        if (reachable(page, sources)) {
          visit(page);
        }
      } else if (key === "g") {
        going = event.timeStamp;
      } else if (key === "?") {
        setPanel("Shortcuts");
      } else if (key === "j" || key === "k") {
        const by = key === "j" ? 1 : -1;
        if (over && !over.querySelector("tbody")) {
          follow(by, () => {
            setJobId(null);
            setMachineId(null);
          });
        } else {
          step(over ?? content(), by);
        }
      } else if (key === "/") {
        const field = over ? null : document.querySelector<HTMLElement>("main input[type=search]");
        if (field) {
          field.focus();
        } else {
          setPanel("Search");
        }
      } else {
        const button = over?.querySelector<HTMLElement>(`[data-key="${CSS.escape(key)}"]`);
        if (!button || event.repeat) {
          return;
        }
        button.click();
      }
      event.preventDefault();
    };
    window.addEventListener("click", remember, true);
    window.addEventListener("keydown", press);
    return () => {
      window.removeEventListener("click", remember, true);
      window.removeEventListener("keydown", press);
    };
  }, [visit, sources, setJobId, setMachineId]);
}

/** Models holds only the services the hub links. Every other view is always there. */
const reachable = (page: Page, sources: Sources) =>
  sectionOf[page] !== "Models" || modelViews(sources).some((view) => view === page);

export function Shortcuts({ close }: { close: () => void }) {
  const { sources } = useHub();
  const rows: Array<[string, ...Array<string>]> = [
    ["Search and run actions", mac ? "⌘ K" : "Ctrl K"],
    ["Next and previous, also while one is open", "J", "K"],
    ["Open it", "Enter"],
    ["Close the panel", "Esc"],
    ["Filter the list, or search", "/"],
    ["In a job, run it again", "R"],
    ["In a machine, pause or resume it", "P"],
    ["In a panel, copy for agent", "C"],
    ...[...goes].flatMap(([key, page]): Array<[string, string, string]> =>
      reachable(page, sources)
        ? [[`Go to ${page === "Machine access" ? "Settings" : page}`, "G", key.toUpperCase()]]
        : [],
    ),
    ["Show this list", "?"],
  ];
  return (
    <Modal title="Keyboard shortcuts" close={close}>
      <dl className="shortcuts">
        {rows.map(([name, ...keys]) => (
          <div key={name}>
            <dt>{name}</dt>
            <dd>
              {keys.map((key) => (
                <kbd key={key}>{key}</kbd>
              ))}
            </dd>
          </div>
        ))}
      </dl>
    </Modal>
  );
}
