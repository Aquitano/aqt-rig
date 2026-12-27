import type { ReactNode } from "react";
import { Link, useRouterState } from "@tanstack/react-router";
import { modelViews } from "./features/services/models";
import { useIssues } from "./features/issues";
import { pageAt, paths, useHub, type Page } from "./hub";
import { Mark } from "./ui/brand";
import { pageIcons, Search } from "./ui/icons";

/** How the keyboard opens the search on this system. */
const shortcut = /mac/i.test(navigator.platform) ? "⌘ K" : "Ctrl K";

const machines = ["Telemetry", "Rig", "Disk", "Agents"] as const satisfies ReadonlyArray<Page>;

/** Every view of the dashboard, one click away. A narrow screen shows Navigation and the views under the title instead. */
export function Sidebar() {
  const { open, sources, workload } = useHub();
  const issues = useIssues();
  const page = pageAt(useRouterState({ select: (state) => state.location.pathname }));
  const models = modelViews(sources);
  const active = workload.running + workload.publishing;
  const failing = issues.some((issue) => issue.severity === "failing");
  const item = (name: Page, note?: ReactNode) => {
    const Icon = pageIcons[name];
    return (
      <Link key={name} to={paths[name]} activeOptions={{ exact: true, includeSearch: false }} aria-current={page === name ? "page" : undefined}>
        <Icon />
        {name}
        {note}
      </Link>
    );
  };
  return (
    <aside className="sidebar">
      <Link to={paths.Overview} aria-label="Argus home" className="wordmark">
        <Mark />
        Argus
      </Link>
      <button type="button" className="find" aria-haspopup="dialog" onClick={() => open("Search")}>
        <Search size={15} />
        Search
        <kbd>{shortcut}</kbd>
      </button>
      <nav aria-label="Views">
        {item(
          "Overview",
          issues.length > 0 && (
            <small className={failing ? "count red" : "count amber"}>
              {issues.length}
              <span className="tw:sr-only"> to check</span>
            </small>
          ),
        )}
        {item(
          "Forge",
          active > 0 && (
            <small className="count blue">
              {active}
              <span className="tw:sr-only"> running</span>
            </small>
          ),
        )}
        <h2>Machines</h2>
        {machines.map((name) => item(name))}
        {models.length > 0 && (
          <>
            <h2>Models</h2>
            {models.map((name) => item(name))}
          </>
        )}
        <hr />
        {item("Settings")}
      </nav>
    </aside>
  );
}
