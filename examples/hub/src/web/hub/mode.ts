const root = document.getElementById("root");
export const live = root?.dataset.live === "true";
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

export type Link = { page: Page; project?: string; job?: string; session?: string };

// Reads "#machines", "#/machines" and "#forge?project=x" alike. Anything else is not a view of the hub.
export function parseHash(hash: string): Link | null {
  const [path = "", query = ""] = hash.replace(/^#\/?/, "").split("?");
  const page = byPath.get(`/${path.toLowerCase().replace(/\/+$/, "")}`);
  if (!page) {
    return null;
  }
  const search = new URLSearchParams(query);
  return {
    page,
    project: search.get("project") ?? undefined,
    job: search.get("job") ?? undefined,
    session: search.get("session") ?? undefined,
  };
}
