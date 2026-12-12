import { useHub, type Panel } from "../../hub";
import { Modal } from "../../ui";
import { ConnectModal } from "./connect";
import { Guide } from "./guide";
import { Machine } from "./machine";

export { Credentials } from "./credentials";

export function QuickView({ view, close }: { view: Panel; close: () => void }) {
  const { devices } = useHub();
  if (view === "Connect") {
    return <ConnectModal close={close} />;
  }
  const title = typeof view === "object" ? view.name : "Rig Hub";
  return (
    <Modal key={title} title={title} close={close}>
      {typeof view === "object" ? <Machine m={devices.find((m) => m.name === view.name) ?? view} /> : <Guide />}
    </Modal>
  );
}
