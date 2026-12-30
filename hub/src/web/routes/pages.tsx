import type { ReactNode } from "react";
import { Agents } from "../features/agents/agents";
import { Forge } from "../features/forge/forge";
import { Disk } from "../features/machines/disk";
import { Telemetry } from "../features/machines/machines";
import { Rig } from "../features/machines/rig";
import { Overview } from "../features/overview/overview";
import { Router } from "../features/services/router";
import { Tokens } from "../features/services/tokens";
import { Traces } from "../features/services/traces";
import { Appearance, CommandLine, Integrations, MachineAccess } from "../features/settings/settings";
import type { Page } from "../hub";

export const pages = {
  Overview,
  Telemetry,
  Rig,
  Disk,
  Agents,
  Forge,
  Router,
  Tokens,
  Traces,
  "Machine access": MachineAccess,
  CLI: CommandLine,
  Integrations,
  Appearance,
} satisfies Record<Page, () => ReactNode>;
