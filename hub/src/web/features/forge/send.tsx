import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Send } from "lucide-react";
import { osName, percent } from "../../../domain/fleet";
import { blocked, choose } from "../../../domain/work";
import { live, message, useHub } from "../../hub";
import { Badge, Modal } from "../../ui";

export function SendTask({ project, close }: { project?: string; close: () => void }) {
  const {
    workload: { workers, recipes },
    submit,
  } = useHub();
  const [picked, setPicked] = useState(() => recipes.find((r) => r.project === project) ?? recipes[0]);
  const [target, setTarget] = useState("");
  const task = recipes.find(
    (r) => r.project === picked?.project && r.label === picked.label && r.commit === picked.commit,
  );
  const auto = task && choose(workers, task);
  const destination = target || auto?.name;
  const sending = useMutation({
    mutationFn: async () => {
      if (task) {
        await submit(task, destination ?? "", target || undefined);
      }
    },
    onSuccess: close,
  });
  return (
    <Modal title={live ? "Send a job" : "Send a sample job"} close={close}>
      <p>
        {live
          ? "This submits an advertised Git commit. Use the CLI to include changes from a local checkout."
          : "Simulate an agent offloading a job. No command will run on your machines."}
      </p>
      <label className="field">
        Named job
        <select
          value={task ? recipes.indexOf(task) : ""}
          onChange={(event) => {
            setPicked(recipes[Number(event.target.value)]);
            setTarget("");
            sending.reset();
          }}
        >
          {!task && (
            <option value="" disabled>
              Choose an available job
            </option>
          )}
          {recipes.map((r, i) => (
            <option value={i} key={`${r.project}/${r.label}/${r.commit}`}>
              {r.project} · {r.label} · {r.commit.slice(0, 8)}
            </option>
          ))}
        </select>
      </label>
      {task && (
        <>
          <pre>{task.command ?? `Commit ${task.commit}`}</pre>
          <fieldset className="forge-targets tw:m-0 tw:mt-5 tw:min-w-0 tw:border-0 tw:p-0">
            <legend className="tw:mb-2 tw:p-0 tw:font-[550]">Worker</legend>
            <label>
              <input type="radio" name="worker" checked={!target} onChange={() => setTarget("")} />
              Automatic
              <small>
                {live
                  ? "Matching revision, spare slots and CPU load"
                  : auto
                    ? `${auto.name} · Most free slots`
                    : "No available workers"}
              </small>
            </label>
            {workers.map((w) => {
              const reason = blocked(w, task);
              const m = w.machine;
              const offered = m.host?.info?.offers.some(
                (o) => o.project === task.project && o.task === task.label && o.head === task.commit,
              );
              return (
                <label key={m.name}>
                  <input
                    type="radio"
                    name="worker"
                    disabled={live ? !offered : !!reason}
                    checked={target === m.name}
                    onChange={() => setTarget(m.name)}
                  />
                  <Badge small machine={m} />
                  {m.name}
                  <small>
                    {live && !offered
                      ? "Commit or job unavailable"
                      : (reason ?? `${osName[m.os]} · ${w.free} free · ${percent(m.cpu)} CPU`)}
                  </small>
                </label>
              );
            })}
          </fieldset>
        </>
      )}
      {sending.isError && <p role="alert">{message(sending.error)}</p>}
      <div className="actions">
        <button type="button" className="action" disabled={sending.isPending} onClick={close}>
          Cancel
        </button>
        <button
          type="button"
          className="action primary"
          disabled={!task || sending.isPending || (!live && !destination)}
          onClick={() => sending.mutate()}
        >
          <Send size={15} />
          {sending.isPending
            ? "Submitting…"
            : live
              ? target
                ? `Queue on ${target}`
                : "Queue job"
              : destination
                ? `Send to ${destination}`
                : "No capacity"}
        </button>
      </div>
    </Modal>
  );
}
