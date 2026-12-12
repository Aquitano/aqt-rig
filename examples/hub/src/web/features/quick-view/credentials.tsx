import { useState } from "react";
import { message, requests, useHub } from "../../hub";

export function Credentials({ id, kind }: { id: string; kind: "worker" | "submitter" }) {
  const { refresh } = useHub();
  const [confirm, setConfirm] = useState(false);
  const [error, setError] = useState("");
  return (
    <div className="detail">
      <strong title={id}>{id}</strong>
      <span className="inline">
        {error && <span role="alert">{error}</span>}
        {confirm && (
          <button type="button" onClick={() => setConfirm(false)}>
            Keep
          </button>
        )}
        <button
          type="button"
          className={confirm ? "amber" : ""}
          onClick={async () => {
            if (!confirm) return setConfirm(true);
            try {
              await requests.revoke({ id, kind });
              refresh();
            } catch (e) {
              setError(message(e));
            }
          }}
        >
          {confirm ? "Confirm revocation" : "Revoke"}
        </button>
      </span>
    </div>
  );
}
