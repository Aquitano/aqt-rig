import {
  createHashHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Navigate,
  redirect,
  stringifySearchWith,
} from "@tanstack/react-router";
import type { Sources } from "../contract";
import { openLastHour } from "./features/forge/forge";
import { LoadingServices, modelViews, Models } from "./features/services/models";
import { Machines } from "./features/machines/machines";
import { Settings } from "./features/settings/settings";
import { home, paths, queryClient, searchKeys, type Page, type Search } from "./hub";
import { sourcesQuery } from "./hub/state";
import { pages } from "./routes/pages";
import { Broken, Shell } from "./routes/root";

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}

const text = (value: unknown) => (typeof value === "string" && value ? value : undefined);

function parseSearch(search: string) {
  // Hash history appends the document query to the route query. Only the latter names a project or dialog.
  const suffix = location.search;
  const query = suffix && search.endsWith(suffix) ? search.slice(0, -suffix.length) : search;
  return Object.fromEntries(new URLSearchParams(query));
}

const root = createRootRoute({
  component: Shell,
  errorComponent: Broken,
  notFoundComponent: () => <Navigate to={paths[home]} replace />,
  validateSearch: (search): Search => Object.fromEntries(searchKeys.map((key) => [key, text(search[key])])),
});
const getParentRoute = () => root;
const view = <const Name extends Page>(name: Name) =>
  createRoute({ getParentRoute, path: paths[name], component: pages[name] });
/** An address from before the five pages, kept so that links and bookmarks land on the view that took it over. */
const moved = <const Path extends string>(path: Path, page: Page, arrive?: () => void) =>
  createRoute({
    getParentRoute,
    path,
    beforeLoad: ({ search }) => {
      arrive?.();
      throw redirect({ to: paths[page], search, replace: true });
    },
  });

const machines = createRoute({ getParentRoute, path: "/machines", component: Machines });
const inMachines = () => machines;
const models = createRoute({ getParentRoute, path: "/models", component: Models });
const inModels = () => models;
const settings = createRoute({ getParentRoute, path: "/settings", component: Settings });
const inSettings = () => settings;
const noSources: Sources = { router: null, turnstash: null, traces: null };

const routeTree = root.addChildren([
  createRoute({
    getParentRoute,
    path: "/",
    beforeLoad: () => {
      throw redirect({ to: paths[home], replace: true });
    },
  }),
  view("Overview"),
  machines.addChildren([
    createRoute({ getParentRoute: inMachines, path: "/", component: pages.Telemetry }),
    createRoute({ getParentRoute: inMachines, path: "rig", component: pages.Rig }),
    createRoute({ getParentRoute: inMachines, path: "disk", component: pages.Disk }),
    createRoute({ getParentRoute: inMachines, path: "agents", component: pages.Agents }),
  ]),
  view("Forge"),
  models.addChildren([
    createRoute({
      getParentRoute: inModels,
      path: "/",
      pendingComponent: LoadingServices,
      beforeLoad: async ({ search }) => {
        const { data } = await queryClient.ensureQueryData(sourcesQuery).catch(() => ({ data: noSources }));
        const [first] = modelViews(data);
        throw redirect({ to: first ? paths[first] : paths.Integrations, search, replace: true });
      },
    }),
    createRoute({ getParentRoute: inModels, path: "router", component: pages.Router }),
    createRoute({ getParentRoute: inModels, path: "tokens", component: pages.Tokens }),
    createRoute({ getParentRoute: inModels, path: "traces", component: pages.Traces }),
  ]),
  settings.addChildren([
    createRoute({ getParentRoute: inSettings, path: "/", component: pages["Machine access"] }),
    createRoute({ getParentRoute: inSettings, path: "cli", component: pages.CLI }),
    createRoute({ getParentRoute: inSettings, path: "integrations", component: pages.Integrations }),
    createRoute({ getParentRoute: inSettings, path: "appearance", component: pages.Appearance }),
  ]),
  moved("/activity", "Forge", openLastHour),
  moved("/storage", "Disk"),
  moved("/maintenance", "Rig"),
  moved("/router", "Router"),
  moved("/tokens", "Tokens"),
  moved("/traces", "Traces"),
  moved("/agents", "Agents"),
]);

// The router puts back how far something was scrolled by its place in the document. Each panel lies in the same place, so
// what scrolls in one gets a name of its own, and every panel opens at its top, also after Back or a reload.
let scrolled = 0;
const opened = Date.now();
const seen = new WeakSet<EventTarget>();
window.addEventListener(
  "scroll",
  ({ target }) => {
    if (!target || seen.has(target)) {
      return;
    }
    seen.add(target);
    const inside = [...document.querySelectorAll<HTMLElement>("dialog[open], dialog[open] *")].find((element) => element === target);
    if (inside) {
      inside.dataset.scrollRestorationId = `${opened}-${++scrolled}`;
    }
  },
  true,
);

export const router = createRouter({
  routeTree,
  history: createHashHistory(),
  parseSearch,
  stringifySearch: stringifySearchWith(String),
  scrollRestoration: true,
  defaultPreload: false,
});
