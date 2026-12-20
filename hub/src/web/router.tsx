import {
  createHashHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Navigate,
  redirect,
  stringifySearchWith,
} from "@tanstack/react-router";
import { home, paths, type Page, type Search } from "./hub";
import { pages } from "./routes/pages";
import { Shell } from "./routes/root";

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
  notFoundComponent: () => <Navigate to={paths[home]} replace />,
  validateSearch: (search): Search => ({
    job: text(search.job),
    machine: text(search.machine),
    session: text(search.session),
    project: text(search.project),
  }),
});
const getParentRoute = () => root;
const view = <const Name extends Page>(name: Name) =>
  createRoute({ getParentRoute, path: paths[name], component: pages[name] });

const routeTree = root.addChildren([
  createRoute({
    getParentRoute,
    path: "/",
    beforeLoad: () => {
      throw redirect({ to: paths[home], replace: true });
    },
  }),
  view("Overview"),
  view("Machines"),
  view("Activity"),
  view("Forge"),
  view("Storage"),
  view("Tokens"),
  view("Router"),
  view("Traces"),
  view("Agents"),
  view("Maintenance"),
]);

export const router = createRouter({
  routeTree,
  history: createHashHistory(),
  parseSearch,
  stringifySearch: stringifySearchWith(String),
  scrollRestoration: true,
  defaultPreload: false,
});
