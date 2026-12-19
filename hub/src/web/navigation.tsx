import { Link } from "@tanstack/react-router";
import { Anvil, LayoutGrid, Monitor, Stack, Wrench } from "./ui/icons";
import { paths, useHub } from "./hub";
import { modelViews } from "./features/services/models";

const sections = [
  { name: "Overview", icon: LayoutGrid, to: paths.Overview },
  { name: "Machines", icon: Monitor, to: paths.Telemetry },
  { name: "Forge", icon: Anvil, to: paths.Forge },
  { name: "Models", icon: Stack, to: "/models" },
  { name: "Settings", icon: Wrench, to: paths.Settings },
] as const;

const link =
  "tw:flex tw:items-center tw:gap-[7px] tw:whitespace-nowrap tw:pt-0.5 tw:text-[14.5px] tw:font-[430] tw:text-muted " +
  "tw:transition-colors tw:duration-150 tw:not-aria-[current=page]:hover:text-blue tw:focus-visible:outline-offset-[-2px] " +
  "tw:aria-[current=page]:text-text tw:aria-[current=page]:shadow-[inset_0_-2px_var(--rig)] " +
  "tw:aria-[current=page]:[&_svg]:text-rig tw:max-2xl:gap-[5px] tw:max-2xl:text-[13.5px] tw:max-xs:[&_svg]:hidden";

export function Navigation() {
  const { sources } = useHub();
  const linked = modelViews(sources).length > 0;
  return (
    <nav
      aria-label="Pages"
      className="tw:flex tw:h-full tw:min-w-0 tw:flex-1 tw:gap-[clamp(20px,2.2vw,34px)] tw:max-md:order-3 tw:max-md:h-11 tw:max-md:w-full tw:max-md:flex-none tw:max-md:justify-between tw:max-md:gap-2"
    >
      {sections.map(({ name, icon: Icon, to }) =>
        name === "Models" && !linked ? null : (
          <Link key={name} to={to} className={link} activeOptions={{ includeSearch: false }}>
            <Icon />
            {name}
          </Link>
        ),
      )}
    </nav>
  );
}
