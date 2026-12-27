import { useEffect } from "react";
import type { Sources } from "../../contract";
import { mac, sectionOf, setPanel, useHub, type Page } from "../hub";
import { Modal } from "../ui";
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

function step(scope: Element, by: 1 | -1) {
  const list = [...scope.querySelectorAll<HTMLElement>(stops)].filter((stop) => stop.checkVisibility());
  const row = document.activeElement?.closest("tr");
  const at = list.findIndex((stop) => stop === document.activeElement || (!!row && row.contains(stop)));
  list[at < 0 ? 0 : Math.max(0, Math.min(list.length - 1, at + by))]?.focus();
}

// When G was pressed, in the time of keyboard events.
let going = -Infinity;

/** G and a letter goes to a view, J and K walk through a list, and ? shows this list. None of them works while typing. */
export function useShortcuts() {
  const { visit, sources } = useHub();
  useEffect(() => {
    const press = (event: KeyboardEvent) => {
      const over = [...document.querySelectorAll("dialog[open]")].at(-1);
      if (event.ctrlKey || event.metaKey || event.altKey || document.activeElement?.matches("input, select, textarea") || (over && !over.matches(".sheet"))) {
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
        step(over ?? document.getElementById("content") ?? document.body, key === "j" ? 1 : -1);
      } else {
        return;
      }
      event.preventDefault();
    };
    window.addEventListener("keydown", press);
    return () => window.removeEventListener("keydown", press);
  }, [visit, sources]);
}

/** Models holds only the services the hub links. Every other view is always there. */
const reachable = (page: Page, sources: Sources) =>
  sectionOf[page] !== "Models" || modelViews(sources).some((view) => view === page);

export function Shortcuts({ close }: { close: () => void }) {
  const { sources } = useHub();
  const rows: Array<[string, ...Array<string>]> = [
    ["Search and run actions", mac ? "⌘ K" : "Ctrl K"],
    ["Next and previous in a list", "J", "K"],
    ["Open it", "Enter"],
    ["Close the panel", "Esc"],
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
