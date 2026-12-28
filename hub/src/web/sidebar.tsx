import type { ReactNode } from "react";
import { Link, useRouterState } from "@tanstack/react-router";
import { listedViews } from "./features/services/models";
import type { Issue } from "./features/issues";
import { IssueCount } from "./navigation";
import { CircleQuestionMark } from "lucide-react";
import { mac, pageAt, paths, sectionOf, useHub, type Page } from "./hub";
import { Mark } from "./ui/brand";
import { pageIcons, Search, Wrench } from "./ui/icons";

const machines = ["Telemetry", "Rig", "Disk", "Agents"] as const satisfies ReadonlyArray<Page>;

/** What a view is for, where its name does not say it. */
export const about: Partial<Record<Page, string>> = {
  Forge: "Builds and tests that run on your machines",
  Telemetry: "How busy, full and warm each machine is",
  Rig: "Whether each machine has your latest config",
  Agents: "Which instructions and skills your coding agents have",
  Router: "The AI models your tools reach through CLIProxyAPI",
  Disk: "Free space, and what each machine reads and writes",
  Tokens: "How much you use each AI model, and what it is worth",
  Traces: "Past sessions of your coding agents",
};

/** Every view of the dashboard, one click away. Collapsed it shows only icons, each with its name under the mouse. A narrow screen shows Navigation and the views under the title instead. */
export function Sidebar({ issues, collapsed }: { issues: ReadonlyArray<Issue>; collapsed: boolean }) {
  const { open, sources, workload } = useHub();
  const page = pageAt(useRouterState({ select: (state) => state.location.pathname }));
  const models = listedViews(sources, page);
  const active = workload.running + workload.publishing;
  const item = (name: Page, note?: ReactNode) => {
    const Icon = pageIcons[name];
    return (
      <Link key={name} to={paths[name]} title={collapsed ? undefined : about[name]} data-name={name} activeOptions={{ exact: true, includeSearch: false }} aria-current={page === name ? "page" : undefined}>
        <Icon />
        <span>{name}</span>
        {note}
      </Link>
    );
  };
  return (
    <aside className="sidebar">
      <Link to={paths.Overview} aria-label="Argus home" className="wordmark">
        <Mark />
        <span>Argus</span>
      </Link>
      <button type="button" className="find" data-name="Search" aria-haspopup="dialog" onClick={() => open("Search")}>
        <Search size={15} />
        <span>Search</span>
        <kbd>{mac ? "⌘ K" : "Ctrl K"}</kbd>
      </button>
      <nav aria-label="Views">
        {item("Overview", <IssueCount issues={issues} />)}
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
        <Link to={paths["Machine access"]} data-name="Settings" activeOptions={{ includeSearch: false }} aria-current={sectionOf[page] === "Settings" ? "page" : undefined}>
          <Wrench />
          <span>Settings</span>
        </Link>
        <button type="button" data-name="Help" aria-haspopup="dialog" onClick={() => open("Shortcuts")}>
          <CircleQuestionMark size={16} />
          <span>Help</span>
          <kbd>?</kbd>
        </button>
      </nav>
    </aside>
  );
}
