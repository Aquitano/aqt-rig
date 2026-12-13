import { ArrowUpRight } from "lucide-react";
import type { Catalog } from "../../../contract";
import { useHub } from "../../hub";
import { Detail } from "../../ui";

export function Rollout({ changes }: { changes: Catalog["changes"] }) {
  const { devices } = useHub();
  if (!changes.length) {
    return null;
  }
  return (
    <section className="rollout tw:mt-5">
      <h2 className="tw:mb-3.5">Review and rollout</h2>
      {changes.map((change) => (
        <details key={change.number}>
          <summary>
            <span>
              #{change.number} · {change.path}
            </span>
            <span className={change.state === "merged" ? "green" : "blue"}>
              {change.state}
              {change.merge && ` · ${change.applied.length} / ${devices.length} applied`}
            </span>
          </summary>
          <Detail name="Branch">{change.branch}</Detail>
          {change.merge && (
            <Detail name="Merge">
              <code>{change.merge.slice(0, 10)}</code>
            </Detail>
          )}
          {change.merge &&
            devices.map((m) => {
              const applied = change.applied.includes(m.name);
              return (
                <Detail key={m.name} name={m.name}>
                  <span className={applied ? "green" : "muted"}>
                    {applied
                      ? "Applied"
                      : change.checkedOut.includes(m.name)
                        ? "Checked out"
                        : change.unknown.includes(m.name)
                          ? "Unknown"
                          : "Pending"}
                  </span>
                </Detail>
              );
            })}
          {change.url && (
            <a className="blue more inline" href={change.url} target="_blank" rel="noreferrer">
              View pull request <ArrowUpRight size={16} />
            </a>
          )}
        </details>
      ))}
    </section>
  );
}
