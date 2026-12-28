import { useEffect, useEffectEvent } from "react";
import type { Sources } from "../../contract";
import { heldUp, offersAgain, rerunOf, unsettled } from "../../domain/work";
import { act, dismiss, flipped, mac, paths, say, sectionOf, setPanel, useDismissed, useHub, type Page } from "../hub";
import { Modal } from "../ui";
import { entriesIn, follow, isListed, forgetRow, notePress, noteRow } from "../ui/origin";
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
  const { visit, sources, devices, jobs, workload, now, reserve, submit, setJobId } = useHub();
  const dismissed = useDismissed();
  // What P, R and E do in the panel of a row, from the row itself.
  const onRow = useEffectEvent((key: string, row: HTMLElement, scope: Element) => {
    const id = row.dataset.opens;
    const machine = workload.workers.find((worker) => worker.machine.name === id)?.machine;
    if (key === "p" && devices.some(({ name }) => name === id) && !location.hash.startsWith(`#${paths.Agents}`)) {
      if (machine) {
        act(() => reserve(machine), () => reserve(flipped(machine)), machine.name);
      } else {
        say(`${id} takes no jobs, so there is nothing to pause`);
      }
    }
    if ((key === "r" || key === "e") && devices.some(({ name }) => name === id)) {
      say(`${key.toUpperCase()} works on jobs, not on machines`);
    }
    const job = jobs.find((job) => job.id === id);
    if (!job) {
      if ((key === "r" || key === "e") && row.closest(".jobs")) {
        say("It is an older job. Open it with Enter first");
      }
      return;
    }
    if (key === "p") {
      say("P pauses machines, not jobs");
    }
    if (key === "r" && (job.finished === null || job.bytes || !offersAgain(job, devices))) {
      say(job.finished === null ? "It has not ended yet" : job.bytes ? "It included local changes. Run it again from your checkout" : `${job.pin ?? "No machine"} ${job.pin ? "does not offer" : "offers"} this job now`);
    } else if (key === "r") {
      const rerun = rerunOf(job, jobs);
      if (rerun) {
        noteRow(row);
        setJobId(rerun.id);
      } else if (heldUp(job, workload.workers)) {
        say("No machine takes it now. Open it with Enter to send it anyway.");
      } else if (!sending.has(job.id)) {
        sending.add(job.id);
        noteRow(row);
        say(`Sending ${job.project} · ${job.task}…`);
        act(() =>
          submit({ project: job.project, label: job.task, commit: job.commit }, job.pin ?? undefined)
            .then(
              () => `Sent ${job.project} · ${job.task} again`,
              (error: unknown) => {
                forgetRow();
                throw error;
              },
            )
            .finally(() => sending.delete(job.id)),
        );
      }
    }
    if (key === "e" && !unsettled(jobs, dismissed, now).includes(job)) {
      say("It is not under Needs attention");
    } else if (key === "e") {
      // The row can go, so the focus moves on before.
      step(scope, 1);
      if (row.contains(document.activeElement)) {
        step(scope, -1);
      }
      dismiss(job.id);
      say(`Dismissed ${job.project} · ${job.task}`, false, () => dismiss(job.id, false), job.id);
    }
  });
  useEffect(() => {
    const press = (event: KeyboardEvent) => {
      const over = [...document.querySelectorAll<HTMLElement>("dialog[open]")].at(-1);
      // Chrome closes every dialog that opened without a press since the last one, such as after a reload. Escape means one.
      if (event.key === "Escape" && over && !event.defaultPrevented && !event.isComposing) {
        event.preventDefault();
        going = -Infinity;
        if (!event.repeat) {
          over.dispatchEvent(new Event("cancel", { cancelable: true }));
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
        if (!button && row && !event.repeat) {
          onRow(key, row, over ?? content());
        }
        if (!button || event.repeat) {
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

/** Models holds only the services the hub links. Every other view is always there. */
const reachable = (page: Page, sources: Sources) =>
  sectionOf[page] !== "Models" || modelViews(sources).some((view) => view === page);

const names = [
  ["Forge", "Sends builds and tests to your machines and shows how they went"],
  ["Worker", "The program on a machine that reports to Argus and runs its jobs"],
  ["Rig", "Keeps the config of all your machines the same, from one Git repository"],
  ["Hub", "The server behind this page"],
  ["Turnstash", "An archive of your coding agents’ sessions. Tokens and Traces read from it"],
  ["CLIProxyAPI", "Passes AI calls from your tools on to the companies. Router reads from it"],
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
