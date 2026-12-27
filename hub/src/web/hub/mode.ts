const root = document.getElementById("root");
export const trial = root?.dataset.trial === "true";
export const mac = /mac/i.test(navigator.platform);
export const pilot = root?.dataset.pilot === "true";

export const paths = {
  Overview: "/overview",
  Telemetry: "/machines",
  Rig: "/machines/rig",
  Disk: "/machines/disk",
  Agents: "/machines/agents",
  Forge: "/forge",
  Router: "/models/router",
  Tokens: "/models/tokens",
  Traces: "/models/traces",
  "Machine access": "/settings",
  "Command line": "/settings/cli",
  Integrations: "/settings/integrations",
  Appearance: "/settings/appearance",
} as const;
export type Page = keyof typeof paths;
export const home: Page = pilot ? "Router" : "Overview";

/** The page of the navigation each view belongs to. */
export const sectionOf = {
  Overview: "Overview",
  Telemetry: "Machines",
  Rig: "Machines",
  Disk: "Machines",
  Agents: "Machines",
  Forge: "Forge",
  Router: "Models",
  Tokens: "Models",
  Traces: "Models",
  "Machine access": "Settings",
  "Command line": "Settings",
  Integrations: "Settings",
  Appearance: "Settings",
} as const satisfies Record<Page, string>;

const byPath = new Map<string, Page>();
for (const page of Object.keys(paths)) {
  if (isPage(page)) {
    byPath.set(paths[page], page);
  }
}
// #/models waits for the linked services before it picks a view, and its title is that of the first view while it waits.
byPath.set("/models", "Router");

function isPage(name: string): name is Page {
  return Object.hasOwn(paths, name);
}

export function pageAt(pathname: string): Page {
  return byPath.get(pathname.toLowerCase().replace(/\/+$/, "")) ?? home;
}
