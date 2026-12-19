import { ArrowUpRight } from "lucide-react";
import { absent, count, lastHour, total } from "../../../domain/fleet";
import { routerHealth } from "../../../domain/traffic";
import { useHub } from "../../hub";
import { Detail, Metric, Tabs } from "../../ui";
import { Network } from "../../ui/icons";
import { Chart } from "../../ui/chart";
import { ago, useChoice } from "../shared";
import { ms, success, successTone } from "./format";

const charts = ["Inference", "Volume", "Catalog"] as const;
// The empty choice follows the data: inference once calls are observed, the catalog until then.
const modes = ["", ...charts] as const;

export function RouterReadings() {
  const { sources, now } = useHub();
  const { router, traffic: t } = sources;
  const [mode, choose] = useChoice("router.chart", modes);
  const { state, tone } = routerHealth(sources, now);
  const show = mode || (t?.count ? "Inference" : "Catalog");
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
  const owners = new Set(catalog?.models.map((m) => m.owned_by || "Unspecified")).size;
  const since = router ? ago(now, router.at) : "";
  const observed = t?.seen ? ago(now, t.seen) : "Waiting";
  return (
    <>
      <div className="metrics framed compact">
        <Metric
          label="Models"
          value={models ?? absent}
          sub={catalog ? `${owners} catalog ${owners === 1 ? "owner" : "owners"}` : "Catalog unavailable"}
        />
        {t ? (
          <>
            <Metric label="Calls" value={count(t.count)} sub={t.limited ? "Latest 20,000 calls" : "Last hour"} />
            <Metric
              label="Success"
              value={<span className={successTone(t)}>{success(t)}</span>}
              sub={`${t.failed} failed`}
            />
            <Metric
              label="First token"
              value={ms(t.first)}
              sub={`Median · ${t.streams} ${t.streams === 1 ? "stream" : "streams"}`}
            />
          </>
        ) : (
          <>
            <Metric label="Model owners" value={owners} sub="CLIProxyAPI catalog" />
            <Metric label="Catalog checks" value={checks} sub="Last hour" />
            <Metric label="Peak latency" value={ms(peak)} sub="Catalog · Last hour" />
          </>
        )}
      </div>
      <div className="overview-columns router-columns">
        {show === "Catalog" ? (
          <Chart
            title="Catalog latency"
            controls={controls}
            labels={["Mean", "Peak"]}
            samples={minutes.map((at) => [times.get(at)?.mean ?? null, times.get(at)?.peak ?? null])}
            summary={[mean, peak]}
            peak={`Peak · ${ms(peak)}`}
            format={ms}
            caption="Model list · /v1/models"
            detail={`${checks} successful checks`}
          />
        ) : show === "Volume" ? (
          <Chart
            title="Call volume"
            controls={controls}
            labels={["Calls", "Failed"]}
            samples={minutes.map((at) => [requests.get(at)?.count ?? null, requests.get(at)?.failed ?? null])}
            summary={[t?.count ?? null, t?.failed ?? null]}
            peak="Per minute"
            format={(n) => (n === null ? absent : count(n))}
            caption="Upstream executions"
            detail="Retries count separately"
          />
        ) : (
          <Chart
            title="Request latency"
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
        <section>
          <div className="section-title">
            <h2>Model access</h2>
            <small>{since}</small>
          </div>
          <div className="provider-title section-title">
            <h2 className="inline">
              <Network size={20} className="blue" /> CLIProxyAPI
            </h2>
            <span className={`status ${tone}`}>
              <i className="dot" />
              {state}
            </span>
          </div>
          <Detail name="Model catalog">
            {catalog
              ? `${models} listed · ${ms(timings.at(-1)?.mean ?? null)} avg`
              : (router?.error ?? "Not linked")}
          </Detail>
          <Detail name="Usage observer">{t ? observed : "Not linked"}</Detail>
          {t ? (
            <>
              <Detail name="Last call">
                {t.recent[0] ? ago(now, t.recent[0].at) : "No calls this hour"}
              </Detail>
              <Detail name="Events dropped">
                {t.seen === null ? (
                  absent
                ) : (
                  <span className={t.dropped ? "amber" : ""}>{t.dropped} since start</span>
                )}
              </Detail>
            </>
          ) : (
            <>
              <Detail name="Model API key">{catalog?.auth ? "Configured" : "None supplied"}</Detail>
              <p className="explain">
                Connect the usage observer to measure inference. The catalog check only lists models.
              </p>
            </>
          )}
          {catalog?.panel && (
            <a className="section-title more green" target="_blank" rel="noreferrer" href={catalog.panel}>
              Manage router <ArrowUpRight size={16} />
            </a>
          )}
        </section>
      </div>
    </>
  );
}
