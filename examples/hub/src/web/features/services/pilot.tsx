import { useMutation } from "@tanstack/react-query";
import { message, pilot, requests, useHub } from "../../hub";

export function Pilot() {
  const { refresh } = useHub();
  const run = useMutation({ mutationFn: () => requests.runPilot(), onSuccess: refresh });
  if (!pilot) return null;
  return (
    <div className="notice tw:flex tw:flex-wrap tw:items-center tw:justify-between tw:gap-3">
      <span>CLIProxyAPI uses a local test provider. Each run includes two successes and one HTTP 400.</span>
      <button
        className="action"
        disabled={run.isPending}
        onClick={() => {
          if (!run.isPending) run.mutate();
        }}
      >
        {run.isPending ? "Sending…" : "Run pilot again"}
      </button>
      {run.error && (
        <span role="alert" className="tw:text-red">
          {message(run.error)}
        </span>
      )}
    </div>
  );
}
