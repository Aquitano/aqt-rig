import { Outlet, useRouterState } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import type { Sources } from "../../../contract";
import { pageAt, useHub, type Page } from "../../hub";
import { sourcesQuery } from "../../hub/state";
import { Views } from "../shared";

const linked = {
  Router: (sources: Sources) => !!(sources.router || sources.traffic),
  Tokens: (sources: Sources) => !!sources.turnstash,
  Traces: (sources: Sources) => !!sources.traces,
} satisfies Partial<Record<Page, (sources: Sources) => boolean>>;
type View = keyof typeof linked;
const views: ReadonlyArray<View> = ["Tokens", "Traces", "Router"];

/** The Models views whose service the hub settings link, in the order the page shows them. */
export const modelViews = (sources: Sources) => views.filter((view) => linked[view](sources));

/** Those views and the open one, so an old address of a view without its service still shows where it is. */
export const listedViews = (sources: Sources, page: Page) => views.filter((view) => linked[view](sources) || view === page);

/** What Models shows until the hub has said which services it links. */
export const LoadingServices = () => (
  <p className="empty" role="status">
    Loading services…
  </p>
);

/** Router, Tokens and Traces: the language model calls behind the fleet's agents. */
export function Models() {
  const { sources } = useHub();
  const feeds = useQuery(sourcesQuery);
  const page = pageAt(useRouterState({ select: (state) => state.location.pathname }));
  return feeds.data || feeds.isError ? (
    <>
      <Views label="Model views" views={listedViews(sources, page)} />
      <Outlet />
    </>
  ) : (
    <LoadingServices />
  );
}
