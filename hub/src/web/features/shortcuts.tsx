import { useEffect, useEffectEvent } from "react";
import type { Job, Sources } from "../../contract";
import { heldUp, offersAgain, rerunOf, unsettled } from "../../domain/work";
import { act, askToClose, dismiss, flipped, mac, paths, say, sectionOf, setPanel, toggleSidebar, topDialog, useDismissed, useHub, type Page } from "../hub";
import { Modal } from "../ui";
import { entriesIn, follow, isListed, forgetRow, notePress, noteRow } from "../ui/origin";
import { sent } from "./forge/jobs";
import { modelViews } from "./services/models";
import { jobName } from "./words";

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

const content = () => document.getElementById("content") ?? document.body;

function step(scope: Element, by: 1 | -1) {
  const list = entriesIn(scope);
  const row = document.activeElement?.closest("tr");
  const at = list.findIndex((stop) => stop === document.activeElement || (!!row && row.contains(stop)));
  list[at < 0 ? 0 : Math.max(0, Math.min(list.length - 1, at + by))]?.focus();
}

// When G was pressed, in the time of keyboard events.
let going = -Infinity;
// The jobs R sends again now. The hub can take a while to answer, and a second R must not send another.
const sending = new Set<string>();

/** G and a letter goes to a view, J and K walk through a list, and ? shows this list. None of them works while typing. */
export function useShortcuts() {
  const { visit, sources, devices, jobs, workload, now, reserve, submit, cancel, setJobId } = useHub();
  const dismissed = useDismissed();
  const pause = (id: string) => {
    const machine = workload.workers.find((worker) => worker.machine.name === id)?.machine;
    if (machine) {
      act(() => reserve(machine), () => reserve(flipped(machine)), id);
    } else {
      say(`${id} takes no jobs, so there is nothing to pause`);
    }
  };
  const runAgain = (job: Job, row: HTMLElement) => {
    const rerun = rerunOf(job, jobs);
    if (job.finished === null) {
      say("It has not ended yet");
    } else if (job.bytes) {
      say("It included local changes. Run it again from your checkout");
    } else if (!offersAgain(job, devices)) {
      say(job.pin ? `${job.pin} does not offer this job now` : "No machine offers this job now");
    } else if (rerun) {
      noteRow(row);
      setJobId(rerun.id);
    } else if (heldUp(job, workload.workers)) {
      say("No machine takes it now. Open it with Enter to send it anyway.");
    } else if (!sending.has(job.id)) {
      sending.add(job.id);
      noteRow(row);
      say(`Sending ${jobName(job)}…`);
      const submitted = submit(job, job.pin)
        .catch((error: unknown) => {
          forgetRow();
          throw error;
        })
        .finally(() => sending.delete(job.id));
      void sent(jobName(job), submitted, cancel);
    }
  };
  const settle = (job: Job, row: HTMLElement, scope: Element) => {
    if (!unsettled(jobs, dismissed, now).includes(job)) {
      say("It is not under Needs attention");
      return;
    }
    // The row can go, so the focus moves on before.
    step(scope, 1);
    if (row.contains(document.activeElement)) {
      step(scope, -1);
    }
    dismiss(job.id);
    say(`Dismissed ${jobName(job)}`, false, () => dismiss(job.id, false), job.id);
  };
  // What P, R and E do in the panel of a row, from the row itself.
  const onRow = useEffectEvent((key: string, row: HTMLElement, scope: Element) => {
    const id = row.dataset.opens ?? "";
    const job = jobs.find((job) => job.id === id);
    const isMachine = devices.some(({ name }) => name === id);
    if (key === "p") {
      if (job) {
        say("P pauses machines, not jobs");
      } else if (isMachine && !location.hash.startsWith(`#${paths.Agents}`)) {
        pause(id);
      }
    } else if (key === "r" || key === "e") {
      if (isMachine) {
        say(`${key.toUpperCase()} works on jobs, not on machines`);
      } else if (!job && row.closest(".jobs")) {
        say("It is an older job. Open it with Enter first");
      } else if (job && key === "r") {
        runAgain(job, row);
      } else if (job) {
        settle(job, row, scope);
      }
    }
  });
  useEffect(() => {
    const press = (event: KeyboardEvent) => {
      const over = topDialog();
      if ((event.ctrlKey || event.metaKey) && !event.altKey && !event.shiftKey && event.key.toLowerCase() === "b" && hasSidebar()) {
        event.preventDefault();
        if (!event.repeat) {
          toggleSidebar();
        }
        return;
      }
      // Chrome closes every dialog that opened without a press since the last one, such as after a reload. Escape means one.
      if (event.key === "Escape" && over && !event.defaultPrevented && !event.isComposing) {
        event.preventDefault();
        going = -Infinity;
        if (!event.repeat) {
          askToClose(over);
        }
        return;
      }
      if (event.ctrlKey || event.metaKey || event.altKey || document.activeElement?.matches("input:not([type=radio], [type=checkbox]), select, textarea") || (over && !over.matches(".sheet"))) {
        return;
      }
      const key = event.key.toLowerCase();
      const page = event.timeStamp - going < 4000 ? goes.get(key) : undefined;
      going = -Infinity;
      if (page) {
        if (reachable(page, sources)) {
          visit(page);
          // The focus leaves the link of another view, so Enter does not open that one again.
          content().focus({ preventScroll: true });
        }
      } else if (key === "g") {
        going = event.timeStamp;
      } else if (key === "?") {
        setPanel("Shortcuts");
      } else if (key === "j" || key === "k") {
        const by = key === "j" ? 1 : -1;
        if (over && isListed(over) && !over.querySelector("tbody")) {
          follow(over, by);
        } else {
          step(over ?? content(), by);
        }
      } else if (key === "/") {
        const field = (over ?? content()).querySelector<HTMLElement>("input[type=search]");
        if (field) {
          field.focus();
        } else {
          setPanel("Search");
        }
      } else {
        const button = over?.querySelector<HTMLElement>(`[data-key="${CSS.escape(key)}"]`);
        const row = document.activeElement?.closest<HTMLElement>("[data-opens]");
        if (event.repeat) {
          return;
        }
        if (!button) {
          if (row) {
            onRow(key, row, over ?? content());
          }
          return;
        }
        button.click();
      }
      event.preventDefault();
    };
    window.addEventListener("click", notePress, true);
    window.addEventListener("keydown", press);
    return () => {
      window.removeEventListener("click", notePress, true);
      window.removeEventListener("keydown", press);
    };
  }, [visit, sources]);
}

/** A narrow window shows tabs instead. */
const hasSidebar = () => window.matchMedia("(min-width: 1001px)").matches;

/** Models holds only the services the hub links. Every other view is always there. */
const reachable = (page: Page, sources: Sources) =>
  sectionOf[page] !== "Models" || modelViews(sources).some((view) => view === page);

const names = [
  ["Forge", "Sends builds and tests to your machines and shows how they went"],
  ["Worker", "The program on a machine that reports to Argus and runs its jobs"],
  ["Rig", "Keeps the config of all your machines the same, from one Git repository"],
  ["Hub", "The server behind this page"],
  ["Turnstash", "An archive of your coding agents’ sessions. Tokens and Traces read from it"],
  ["CLIProxyAPI", "Sends AI calls from your tools to the AI companies. Router reads from it"],
] as const;

export function Shortcuts({ close }: { close: () => void }) {
  const { sources } = useHub();
  const rows: Array<[string, ...Array<string>]> = [
    ["Search and run actions", mac ? "⌘ K" : "Ctrl K"],
    ["Next and previous, also while one is open", "J", "K"],
    ["Open it", "Enter"],
    ["Close the panel", "Esc"],
    ["Filter the list, or search", "/"],
    ["On a job, run it again", "R"],
    ["On a failed job, dismiss it", "E"],
    ["On a machine, pause or resume it", "P"],
    ["In a panel, copy for agent", "C"],
    ...[...goes].flatMap(([key, page]): Array<[string, string, string]> =>
      reachable(page, sources)
        ? [[`Go to ${page === "Machine access" ? "Settings" : page}`, "G", key.toUpperCase()]]
        : [],
    ),
    ...(hasSidebar() ? [["Collapse or expand the sidebar", mac ? "⌘ B" : "Ctrl B"] satisfies [string, string]] : []),
    ["Show this help", "?"],
  ];
  return (
    <Modal title="Help" close={close} wide>
      <div className="help">
        <section>
          <h3>What the names mean</h3>
          <dl className="names">
            {names.map(([name, meaning]) => (
              <div key={name}>
                <dt>{name}</dt>
                <dd>{meaning}</dd>
              </div>
            ))}
          </dl>
        </section>
        <section>
          <h3>Keyboard shortcuts</h3>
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
        </section>
      </div>
    </Modal>
  );
}
