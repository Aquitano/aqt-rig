const root = document.getElementById("root");
export const trial = root?.dataset.trial === "true";
export const pilot = root?.dataset.pilot === "true";

export const paths = {
  Overview: "/overview",
  Machines: "/machines",
  Activity: "/activity",
  Forge: "/forge",
  Storage: "/storage",
  Tokens: "/tokens",
  Router: "/router",
  Traces: "/traces",
  Agents: "/agents",
  Maintenance: "/maintenance",
} as const;
export type Page = keyof typeof paths;
export const home: Page = pilot ? "Router" : "Overview";

const byPath = new Map<string, Page>();
for (const page of Object.keys(paths)) {
  if (isPage(page)) {
    byPath.set(paths[page], page);
  }
}

function isPage(name: string): name is Page {
  return Object.hasOwn(paths, name);
}

export function pageAt(pathname: string): Page {
  return byPath.get(pathname.toLowerCase().replace(/\/+$/, "")) ?? home;
}
