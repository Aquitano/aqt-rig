import { Link } from "@tanstack/react-router";
import { useEffect, useRef, useState } from "react";
import {
  Activity,
  Bot,
  ChartNoAxesColumn,
  ChevronLeft,
  ChevronRight,
  Database,
  Layers,
  LayoutGrid,
  Monitor,
  Route,
  Waypoints,
  Wrench,
  type LucideIcon,
} from "lucide-react";
import { paths, type Page } from "./hub";

const views: Array<[Page, LucideIcon]> = [
  ["Overview", LayoutGrid],
  ["Machines", Monitor],
  ["Activity", Activity],
  ["Forge", Layers],
  ["Storage", Database],
  ["Tokens", ChartNoAxesColumn],
  ["Router", Waypoints],
  ["Traces", Route],
  ["Agents", Bot],
  ["Maintenance", Wrench],
];

const edge =
  "tw:absolute tw:top-0 tw:grid tw:h-full tw:w-8 tw:place-items-center tw:text-muted tw:outline-offset-[-3px]";
const link =
  "tw:flex tw:items-center tw:gap-[7px] tw:whitespace-nowrap tw:pt-0.5 tw:text-[14.5px] tw:font-[430] tw:text-muted " +
  "tw:transition-colors tw:duration-150 tw:not-aria-[current=page]:hover:text-blue tw:focus-visible:outline-offset-[-2px] " +
  "tw:aria-[current=page]:text-text tw:aria-[current=page]:shadow-[inset_0_-2px_var(--blue)] " +
  "tw:aria-[current=page]:[&_svg]:text-blue tw:max-2xl:gap-[5px] tw:max-2xl:text-[13.5px]";

function reveal(strip: HTMLElement, item: HTMLElement) {
  const start = item.offsetLeft;
  if (start < strip.scrollLeft || start + item.offsetWidth > strip.scrollLeft + strip.clientWidth) {
    strip.scrollTo({ left: start + (item.offsetWidth - strip.clientWidth) / 2, behavior: "instant" });
  }
}

export function Navigation({ page }: { page: Page }) {
  const strip = useRef<HTMLElement>(null);
  const [atStart, setAtStart] = useState(true);
  const [atEnd, setAtEnd] = useState(true);
  function updateEdges() {
    const root = strip.current;
    if (!root) {
      return;
    }
    const start = root.scrollLeft < 1;
    const end = root.scrollLeft + root.clientWidth >= root.scrollWidth - 1;
    // An edge button disappears when the strip reaches its end. Focus moves to the nearest view instead of the page.
    if (start && document.activeElement === root.previousElementSibling) {
      root.querySelector<HTMLAnchorElement>("a:first-child")?.focus({ preventScroll: true });
    }
    if (end && document.activeElement === root.nextElementSibling) {
      root.querySelector<HTMLAnchorElement>("a:last-child")?.focus({ preventScroll: true });
    }
    setAtStart(start);
    setAtEnd(end);
  }
  useEffect(() => {
    const root = strip.current;
    const current = root?.querySelector<HTMLAnchorElement>("[aria-current]");
    if (!root) {
      return;
    }
    const observer = new ResizeObserver(() => {
      if (current) {
        reveal(root, current);
      }
      updateEdges();
    });
    observer.observe(root);
    if (current) {
      observer.observe(current);
    }
    return () => observer.disconnect();
  }, [page]);
  const scroll = (direction: number) =>
    strip.current?.scrollBy({ left: direction * strip.current.clientWidth * 0.8 });
  return (
    <div className="tw:relative tw:h-full tw:min-w-0 tw:flex-1 tw:max-md:order-3 tw:max-md:mx-[18px] tw:max-md:h-11 tw:max-md:w-[calc(100%-36px)] tw:max-md:flex-none">
      {!atStart && (
        <button
          type="button"
          className={`${edge} tw:right-full`}
          aria-label="Show earlier views"
          onClick={() => scroll(-1)}
        >
          <ChevronLeft size={16} />
        </button>
      )}
      <nav
        aria-label="Fleet views"
        ref={strip}
        onScroll={updateEdges}
        className="tw:relative tw:flex tw:h-full tw:justify-between tw:gap-[clamp(16px,1.65vw,26px)] tw:overflow-x-auto tw:scroll-smooth tw:scroll-px-1.5 tw:[scrollbar-width:none] tw:max-2xl:gap-[14px] tw:max-lg:gap-[21px] tw:max-md:gap-3"
      >
        {views.map(([name, Icon]) => (
          <Link
            key={name}
            to={paths[name]}
            className={link}
            activeOptions={{ includeSearch: false }}
            onFocus={({ currentTarget }) => {
              if (strip.current && currentTarget.matches(":focus-visible")) {
                reveal(strip.current, currentTarget);
              }
            }}
          >
            <Icon size={15} />
            {name}
          </Link>
        ))}
      </nav>
      {!atEnd && (
        <button type="button" className={`${edge} tw:left-full`} aria-label="Show more views" onClick={() => scroll(1)}>
          <ChevronRight size={16} />
        </button>
      )}
    </div>
  );
}
