import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { osName, percent } from "../../../domain/fleet";
import { blocked, heldUp } from "../../../domain/work";
import { mac, message, useHub } from "../../hub";
import { blocks } from "../words";
import { saySent } from "./jobs";
import { Send } from "../../ui/icons";
import { Badge, CopyButton, Modal } from "../../ui";

export function SendTask({ project, close }: { project?: string; close: () => void }) {
  const {
    workload: { workers, recipes },
    submit,
    cancel,
  } = useHub();
  const [picked, setPicked] = useState(() => recipes.find((r) => r.project === project) ?? recipes[0]);
  const [target, setTarget] = useState("");
  const task = recipes.find(
    (r) => r.project === picked?.project && r.label === picked.label && r.commit === picked.commit,
  );
  // Whether every machine that could take it takes no jobs at all now. A full one frees a slot by itself.
  const waits = !!task && heldUp({ project: task.project, task: task.label, commit: task.commit, pin: target || null }, workers);
  const sending = useMutation({
    mutationFn: async () => {
      if (task) {
        saySent(`${task.project} · ${task.label}`, await submit(task, target || undefined), cancel);
      }
    },
    onSuccess: close,
  });
  return (
    <Modal title="Send a job" close={close}>
      <form
        onSubmit={(event) => {
          event.preventDefault();
          if (task && !sending.isPending) {
            sending.mutate();
          }
        }}
        onKeyDown={(event) => {
          if (event.key === "Enter" && (event.ctrlKey || event.metaKey)) {
            event.preventDefault();
            event.currentTarget.requestSubmit();
          }
        }}
      >
      <p>Runs the commit your machines have now. To include changes you have not committed, send the job from the CLI.</p>
      <label className="field">
        Job
        <select
          data-autofocus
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
          <div className="code">
            <pre>Commit {task.commit}</pre>
            <CopyButton text={task.commit} label="Copy commit" />
          </div>
          <fieldset className="forge-targets tw:m-0 tw:mt-5 tw:min-w-0 tw:border-0 tw:p-0">
            <legend className="tw:mb-2 tw:p-0 tw:font-[550]">Machine</legend>
            <label>
              <input type="radio" name="worker" checked={!target} onChange={() => setTarget("")} />
              Automatic
              <small>Prefers a free machine with this commit</small>
            </label>
            {workers.map((w) => {
              const reason = blocked(w, task);
              const m = w.machine;
              const offered = m.host.info?.offers.some(
                (o) => o.project === task.project && o.task === task.label && o.head === task.commit,
              );
              return (
                <label key={m.name}>
                  <input
                    type="radio"
                    name="worker"
                    disabled={!offered}
                    checked={target === m.name}
                    onChange={() => setTarget(m.name)}
                  />
                  <Badge small machine={m} />
                  {m.name}
                  <small>
                    {!offered
                      ? m.host.info?.offers.some((o) => o.project === task.project && o.task === task.label)
                        ? "Has another commit"
                        : "Does not offer this job"
                      : reason ? blocks[reason] : `${osName[m.os]} · ${w.free} free · ${percent(m.cpu)} CPU`}
                  </small>
                </label>
              );
            })}
          </fieldset>
          {/* Always two lines high, so a choice never moves the rows above it. */}
          <p className="tw:mt-3 tw:min-h-[3.2em]" role="status">
            {waits ? (
              <>
                <span className="amber">{target || "No machine that offers it"} takes {target ? "no " : ""}jobs now.</span> This one waits until that changes, and is cancelled after a day.
              </>
            ) : (
              `It starts as soon as ${target || "a matching machine"} has a free slot.`
            )}
          </p>
        </>
      )}
      {sending.isError && <p role="alert">{message(sending.error)}</p>}
      <div className="actions">
        <button type="button" className="action" disabled={sending.isPending} onClick={close}>
          Cancel
        </button>
        <button
          type="submit"
          className="action primary"
          disabled={!task || sending.isPending}
        >
          <Send size={15} />
          {sending.isPending ? "Submitting…" : target ? `Send to ${target}` : "Send job"}
          <kbd>{mac ? "⌘ Enter" : "Ctrl Enter"}</kbd>
        </button>
      </div>
      </form>
    </Modal>
  );
}
