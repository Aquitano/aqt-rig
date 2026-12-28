import { ArrowUpRight } from "lucide-react";
import { absent, count, lastHour, total } from "../../../domain/fleet";
import { routerHealth } from "../../../domain/traffic";
import { useHub } from "../../hub";
import { Detail, Metric, Tabs } from "../../ui";
import { Network } from "../../ui/icons";
import { Chart } from "../../ui/chart";
import { ago, useChoice } from "../shared";
import { ms, success, successTone } from "./format";

const charts = ["Speed", "Calls", "Model list"] as const;
// The empty choice follows the data: speed once calls are measured, the model list until then.
const modes = ["", ...charts] as const;

export function RouterReadings() {
  const { sources, now } = useHub();
  const { router, traffic: t } = sources;
  const [mode, choose] = useChoice("columns", "router.chart", modes);
  const { state, tone } = routerHealth(sources, now);
  const show = mode || (t?.count ? "Speed" : "Model list");
  const catalog = router?.data;
  const timings = catalog?.timings ?? [];
  const times = new Map(timings.map((s) => [s.at, s]));
  const requests = new Map(t?.timings.map((s) => [Number(s.name), s]));
  const checks = total(timings, (x) => x.checks);
  const mean = checks ? Math.round(total(timings, (x) => x.mean * x.checks) / checks) : null;
  const peak = checks ? Math.max(...timings.map((x) => x.peak)) : null;
  const minutes = lastHour(now);
  const controls = t ? <Tabs label="Router chart" choices={charts} value={show} onChange={choose} /> : null;
  const models = catalog?.models.length;
  const owners = new Set(catalog?.models.map((m) => m.owned_by).filter(Boolean)).size;
  const from = !owners ? "companies not named" : `${owners} ${owners === 1 ? "company" : "companies"}${catalog?.models.some((m) => !m.owned_by) ? " and one not named" : ""}`;
  const since = router ? ago(now, router.at) : "";
  const observed = t?.seen ? ago(now, t.seen) : "Waiting";
  const access = (
    <section>
      <div className="provider-title section-title">
        <h2 className="inline">
          <Network size={20} className="blue" /> CLIProxyAPI
        </h2>
        <small className="tw:mr-auto">{since}</small>
        <span className={`pill ${tone}`}>
          <i className="dot" />
          {state}
        </span>
      </div>
      <p className="explain">
        It passes calls from your tools on to the AI companies, so every tool can use one address.
        {!t && (
          <>
            {" "}
            Argus reads only its list of models so far. To see calls, failures and speed, add the Argus plugin.{" "}
            <a className="blue tw:whitespace-nowrap" href="https://github.com/Aquitano/aqt-rig/blob/main/hub/observer/README.md" target="_blank" rel="noreferrer">
              How to add it
            </a>
          </>
        )}
      </p>
      <Detail name="Model list">
        {catalog
          ? `${models} models from ${from}`
          : (router?.error ?? "Not linked")}
      </Detail>
      {t ? (
        <>
          <Detail name="Last heard from the plugin">{observed}</Detail>
          <Detail name="Last call">
            {t.recent[0] ? ago(now, t.recent[0].at) : "No calls this hour"}
          </Detail>
          <Detail name="Calls it lost">
            {t.seen === null ? (
              absent
            ) : (
              <span className={t.dropped ? "amber" : ""}>{t.dropped} since start</span>
            )}
          </Detail>
        </>
      ) : (
        catalog && <Detail name="API key for the list">{catalog.auth ? "Set" : "Not needed"}</Detail>
      )}
      {catalog?.panel && (
        <a className="section-title more blue" target="_blank" rel="noreferrer" href={catalog.panel}>
          Manage router <ArrowUpRight size={16} />
        </a>
      )}
    </section>
  );
  if (!t) {
    return <div className="tw:mb-8">{access}</div>;
  }
  return (
    <>
      {t && (
        <div className="metrics">
          <Metric
            label="Models"
            value={models ?? absent}
            sub={catalog ? `From ${from}` : "The list did not load"}
          />
          <Metric label="Calls" value={count(t.count)} sub={t.limited ? "Latest 20,000 calls" : "Last hour"} />
          <Metric label="Success" value={<span className={successTone(t)}>{success(t)}</span>} sub={`${t.failed} failed`} />
          <Metric label="First token" value={ms(t.first)} sub={`Median · ${t.streams} ${t.streams === 1 ? "stream" : "streams"}`} />
        </div>
      )}
      <div className="overview-columns router-columns">
        {show === "Model list" ? (
          <Chart
            title="How fast the model list loads"
            controls={controls}
            labels={["Mean", "Peak"]}
            samples={minutes.map((at) => [times.get(at)?.mean ?? null, times.get(at)?.peak ?? null])}
            summary={[mean, peak]}
            peak={`Peak · ${ms(peak)}`}
            format={ms}
            caption="Argus checks the list about once a minute"
            detail={`${checks} successful checks`}
          />
        ) : show === "Calls" ? (
          <Chart
            title="Call volume"
            controls={controls}
            labels={["Calls", "Failed"]}
            samples={minutes.map((at) => [requests.get(at)?.count ?? null, requests.get(at)?.failed ?? null])}
            summary={[t?.count ?? null, t?.failed ?? null]}
            peak="Per minute"
            format={(n) => (n === null ? absent : count(n))}
            caption="Calls to the model companies"
            detail="A retry counts as its own call"
          />
        ) : (
          <Chart
            title="How long calls take"
            controls={controls}
            labels={["Median", "P95"]}
            samples={minutes.map((at) => [requests.get(at)?.p50 ?? null, requests.get(at)?.p95 ?? null])}
            summary={[t?.p50 ?? null, t?.p95 ?? null]}
            peak="Per minute"
            format={ms}
            caption="Successful calls"
            detail="P95 · 95th percentile"
          />
        )}
        {access}
      </div>
    </>
  );
}
