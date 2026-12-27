import type { Finding, HubCode } from "../../contract";
import { capacity, percent, type Device } from "../../domain/fleet";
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

/** The warning the page raises itself from the memory readings, for a machine whose memoryFull is set. */
export const memoryWarning = ({ ram, memory }: Device) => ({
  label: "Memory nearly full",
  icon: Pulse,
  message: `${percent(ram)} of ${capacity(memory)} in use for the last five minutes.`,
});
