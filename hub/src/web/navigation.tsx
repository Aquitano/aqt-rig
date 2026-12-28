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

const link =
  "tw:flex tw:items-center tw:gap-[5px] tw:whitespace-nowrap tw:pt-0.5 tw:text-(length:--fs) tw:font-normal tw:text-muted " +
  "tw:transition-colors tw:duration-150 tw:not-aria-[current=page]:hover:text-blue tw:focus-visible:outline-offset-[-2px] " +
  "tw:aria-[current=page]:text-text tw:aria-[current=page]:shadow-[inset_0_-2px_var(--blue)] " +
  "tw:aria-[current=page]:[&_svg]:text-blue tw:max-xs:[&_svg]:hidden tw:max-2xs:gap-[3px] tw:max-2xs:text-[13px]";

/** How many things need the operator, red when one of them is failing. */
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
  const models = modelViews(sources)[0];
  const targets = {
    Overview: paths.Overview,
    Machines: paths.Telemetry,
    Forge: paths.Forge,
    Models: models && paths[models],
    Settings: paths["Machine access"],
  };
  return (
    <nav
      aria-label="Pages"
      className="tw:flex tw:h-full tw:min-w-0 tw:flex-1 tw:gap-[clamp(20px,2.2vw,34px)] tw:max-md:order-3 tw:max-md:h-11 tw:max-md:w-full tw:max-md:flex-none tw:max-md:justify-between tw:max-md:gap-2"
    >
      {sections.map(({ name, icon: Icon }) => {
        const to = targets[name];
        return (
          to && (
            <Link
              key={name}
              to={to}
              className={link}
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
