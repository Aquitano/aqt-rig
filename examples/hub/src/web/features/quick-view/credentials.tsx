import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import type { ClientRef } from "../../../contract";
import { message, requests, useHub } from "../../hub";

export function Credentials({ id, kind }: ClientRef) {
  const { refresh } = useHub();
  const [confirm, setConfirm] = useState(false);
  const revoke = useMutation({ mutationFn: () => requests.revoke({ id, kind }), onSuccess: refresh });
  return (
    <div className="detail">
      <strong title={id}>{id}</strong>
      <span className="inline">
        {revoke.isError && <span role="alert">{message(revoke.error)}</span>}
        {confirm && (
          <button type="button" onClick={() => setConfirm(false)}>
            Keep
          </button>
        )}
        <button
          type="button"
          className={confirm ? "amber" : ""}
          onClick={() => (confirm ? revoke.mutate() : setConfirm(true))}
        >
          {confirm ? "Confirm revocation" : "Revoke"}
        </button>
      </span>
    </div>
  );
}
