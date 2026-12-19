import { Link, useRouterState } from "@tanstack/react-router";
import { Anvil, LayoutGrid, Monitor, Stack, Wrench } from "./ui/icons";
import { pageAt, paths, sectionOf, useHub } from "./hub";
import { modelViews } from "./features/services/models";

const sections = [
  { name: "Overview", icon: LayoutGrid },
  { name: "Machines", icon: Monitor },
  { name: "Forge", icon: Anvil },
  { name: "Models", icon: Stack },
  { name: "Settings", icon: Wrench },
] as const;

const link =
  "tw:flex tw:items-center tw:gap-[7px] tw:whitespace-nowrap tw:pt-0.5 tw:text-[14.5px] tw:font-[430] tw:text-muted " +
  "tw:transition-colors tw:duration-150 tw:not-aria-[current=page]:hover:text-blue tw:focus-visible:outline-offset-[-2px] " +
  "tw:aria-[current=page]:text-text tw:aria-[current=page]:shadow-[inset_0_-2px_var(--rig)] " +
  "tw:aria-[current=page]:[&_svg]:text-rig tw:max-2xl:gap-[5px] tw:max-2xl:text-[13.5px] tw:max-xs:[&_svg]:hidden";

export function Navigation() {
  const { sources } = useHub();
  const page = pageAt(useRouterState({ select: (state) => state.location.pathname }));
  const section = sectionOf[page];
  // With no service linked, Models stays only while one of its views is open, so that view keeps its place.
  const models = modelViews(sources)[0] ?? (section === "Models" ? page : undefined);
  const targets = {
    Overview: paths.Overview,
    Machines: paths.Telemetry,
    Forge: paths.Forge,
    Models: models && paths[models],
    Settings: paths.Settings,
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
            </Link>
          )
        );
      })}
    </nav>
  );
}
