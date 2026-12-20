import type { Panel } from "../../hub";
import { Modal } from "../../ui";
import { ConnectModal } from "./connect";
import { Guide } from "./guide";

export { Credentials } from "./credentials";

export function QuickView({ view, close }: { view: Panel; close: () => void }) {
  if (view === "Connect") {
    return <ConnectModal close={close} />;
  }
  return (
    <Modal title="Argus" close={close}>
      <Guide />
    </Modal>
  );
}
