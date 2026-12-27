import type { ReactNode } from "react";
import { Agents } from "../features/agents/agents";
import { Forge } from "../features/forge/forge";
import { Disk, Rig, Telemetry } from "../features/machines/machines";
import { Overview } from "../features/overview/overview";
import { Router, Tokens, Traces } from "../features/services/services";
import { Appearance, CommandLine, Integrations, MachineAccess } from "../features/settings/settings";
import type { Page } from "../hub";
import { useDrafts } from "./drafts";

function AgentsPage() {
  const { drafts, setDrafts } = useDrafts();
  return <Agents drafts={drafts} setDrafts={setDrafts} />;
}

export const pages = {
  Overview,
  Telemetry,
  Rig,
  Disk,
  Agents: AgentsPage,
  Forge,
  Router,
  Tokens,
  Traces,
  "Machine access": MachineAccess,
  "Command line": CommandLine,
  Integrations,
  Appearance,
} satisfies Record<Page, () => ReactNode>;
