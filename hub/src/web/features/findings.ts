import type { Finding, Host, HubCode } from "../../contract";
import { capacity, fullSince, percent, type Device } from "../../domain/fleet";
import { Bot, Branch, Database, Monitor, Pulse, Wrench, type Icon } from "../ui/icons";

const hub = {
  "report-rejected": { label: "Rig report rejected", icon: Branch },
  "status-failed": { label: "Status collection failed", icon: Branch },
  offline: { label: "Worker offline", icon: Monitor },
  "report-overdue": { label: "No recent report", icon: Branch },
  "inventory-failed": { label: "Agent inventory failed", icon: Bot },
  "disk-below-reserve": { label: "Below disk reserve", icon: Database },
  "disk-nearly-full": { label: "Disk nearly full", icon: Database },
  "reboot-required": { label: "Reboot needed", icon: Wrench },
} satisfies Record<HubCode, { label: string; icon: Icon }>;

/** How a finding is named and drawn. Rig adds codes, so one the hub does not know is named after its code. */
export function presentation(finding: Finding) {
  if (finding.source === "hub") {
    return hub[finding.code];
  }
  const { code } = finding;
  return {
    label: code.charAt(0).toUpperCase() + code.slice(1).replaceAll("-", " "),
    icon: code.startsWith("timer") || code.startsWith("upgrade") ? Wrench : Branch,
  };
}

type Remedy = { next: string; run?: string };

const conflict: Remedy = {
  next: "Two machines changed the same lines. In the config checkout, merge them and keep what both changed, then sync.",
  run: "git merge '@{upstream}'\n# edit the files git names, then git add them\ngit commit --no-edit\naqt-rig sync --repo .",
};

// What Rig's own skill says to do for each code, in skills/aqt-rig/codes.md.
const remedies = new Map<string, Remedy>([
  ["reboot-required", { next: "Restart it when no job runs. Pause new jobs first if it is busy." }],
  ["apply-failed", { next: "This lists what fails. Fix that, then run aqt-rig apply.", run: "aqt-rig apply --dry-run" }],
  ["files-unchecked", { next: "This names what is wrong in the config.", run: "aqt-rig validate" }],
  ["linger-off", { next: "Without this it syncs only while you are logged in.", run: 'sudo loginctl enable-linger "$USER"' }],
  ["push-held", { next: "Commits wait in the config checkout. Look at them, then push.", run: "git push" }],
  ["repo-unreadable", { next: "This names what is wrong in the config.", run: "aqt-rig validate" }],
  ["sync-overdue", { next: "Sync by hand to see why it stopped.", run: "aqt-rig sync" }],
  ["timer-off", { next: "This syncs it on a schedule again.", run: "aqt-rig timer on" }],
  ["timer-outdated", { next: "This replaces the old schedule.", run: "aqt-rig timer on" }],
  ["upgrade-failed", { next: "This shows why, without changing anything. Then run aqt-rig upgrade.", run: "aqt-rig upgrade --dry-run" }],
]);

// An old Rig whose timer holds the path of its binary. The hub's message says the steps in a sentence.
const isOldRig = ({ code, message }: Finding) => code === "report-rejected" && message.includes("timer off");

/** What is wrong, without the steps that `remedy` lists. */
export const cause = (finding: Finding) => (isOldRig(finding) ? finding.message.split(" Upgrade Rig")[0] : finding.message);

/** When a machine whose worker is silent still sent a Rig report, if it did. */
export function aliveSince({ lastReport, seen }: Host) {
  return lastReport && seen && lastReport.at > seen + 60_000 ? lastReport.at : null;
}

/** What to do about a finding. A code nobody wrote a remedy for keeps the command the hub sent. */
export function remedy(finding: Finding, { free, reserve, sync, os, host }: Device): Remedy | null {
  const { code, check, message } = finding;
  if (code === "sync-stopped" && sync === "conflict") {
    return conflict;
  }
  if (isOldRig(finding)) {
    return {
      next: "Upgrade Rig the way you installed it. The timer keeps the path of the old one, so switch it off before and on after.",
      run: "aqt-rig timer off\n# upgrade aqt-rig here\naqt-rig --version\naqt-rig timer on",
    };
  }
  if (code === "offline") {
    return {
      next: `${aliveSince(host) === null ? "Wake the machine. If it is on, see" : "See"} whether its worker runs. This is the command for a worker Rig installed.`,
      run:
        os === "windows"
          ? String.raw`& "$HOME\.local\share\argus\argus-worker.exe" --config "$HOME\.config\argus\rig-worker.json" service status`
          : "~/.local/share/argus/argus-worker --config ~/.config/argus/rig-worker.json service status",
    };
  }
  if (code === "disk-below-reserve") {
    const amount = capacity(Math.max(0.1, reserve - free));
    return { next: host.reserved ? `Free up ${amount}. You paused it too, so resume it after that.` : `Free up ${amount} and it takes jobs again by itself.` };
  }
  if (code === "disk-nearly-full") {
    return { next: "Free up space before jobs or updates fail." };
  }
  const known = remedies.get(code);
  if (known || !check) {
    return known ?? null;
  }
  const upgrades = /upgrade/i.test(message);
  const next = !check.includes("--version")
    ? "This shows the details."
    : upgrades
      ? "Upgrade Rig as described. Then this shows the new version."
      : "This shows which Rig it runs.";
  return { next, run: check };
}

/** The warning the page raises itself from the memory readings, for a machine whose memoryFull is set. */
export function memoryWarning({ host, ram, memory }: Device, now: number) {
  const since = fullSince(host, now);
  return {
    label: "Memory nearly full",
    icon: Pulse,
    message: `${percent(ram)} of ${capacity(memory)} in use${since === null ? ", for more than an hour" : ""}.`,
    since: since ?? undefined,
  };
}

/** What lists the programs that use the most memory. */
export const topMemory = {
  linux: "ps aux --sort=-%mem | head",
  mac: "ps aux -m | head",
  windows: "Get-Process | Sort-Object WS -Descending | Select-Object -First 10",
  unknown: null,
};
