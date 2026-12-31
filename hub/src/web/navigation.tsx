import { Anvil, LayoutGrid, Monitor, Stack, Wrench } from "./ui/icons";
import { Link, useRouterState } from "@tanstack/react-router";
import { pageAt, paths, sectionOf, useHub } from "./hub";
import type { Issue } from "./features/issues";
import { modelViews } from "./features/services/models";

const sections = [
  { name: "Overview", icon: LayoutGrid },
  { name: "Machines", icon: Monitor },
  { name: "Forge", icon: Anvil },
  { name: "Models", icon: Stack },
  { name: "Settings", icon: Wrench },
] as const;

export function IssueCount({ issues }: { issues: ReadonlyArray<Issue> }) {
  const failing = issues.some((issue) => issue.severity === "failing");
  return (
    issues.length > 0 && (
      <small className={failing ? "count red" : "count amber"}>
        {issues.length}
        <span className="tw:sr-only"> to check</span>
      </small>
    )
  );
}

export function Navigation({ issues }: { issues: ReadonlyArray<Issue> }) {
  const { sources } = useHub();
  const page = pageAt(useRouterState({ select: (state) => state.location.pathname }));
  const section = sectionOf[page];
  const models = modelViews(sources)[0] ?? (section === "Models" ? page : undefined);
  const targets = {
    Overview: paths.Overview,
    Machines: paths.Telemetry,
    Forge: paths.Forge,
    Models: models && paths[models],
    Settings: paths["Machine access"],
  };
  return (
    <nav aria-label="Pages" className="pages">
      {sections.map(({ name, icon: Icon }) => {
        const to = targets[name];
        return (
          to && (
            <Link
              key={name}
              to={to}
              activeOptions={{ includeSearch: false }}
              aria-current={section === name ? "page" : undefined}
            >
              <Icon />
              {name}
              {name === "Overview" && <IssueCount issues={issues} />}
            </Link>
          )
        );
      })}
    </nav>
  );
}
