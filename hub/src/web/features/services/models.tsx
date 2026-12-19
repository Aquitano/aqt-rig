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
const views: ReadonlyArray<View> = ["Router", "Tokens", "Traces"];

/** The Models views whose service the hub settings link, in the order the page shows them. */
export const modelViews = (sources: Sources) => views.filter((view) => linked[view](sources));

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
  // A view whose service is not linked keeps its link while it is open, so an old address still shows where it is.
  const shown = views.filter((view) => linked[view](sources) || view === page);
  return feeds.data || feeds.isError ? (
    <>
      <Views label="Model views" views={shown} />
      <Outlet />
    </>
  ) : (
    <LoadingServices />
  );
}
