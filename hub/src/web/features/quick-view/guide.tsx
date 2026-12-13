import { Bot, Download, Layers, LayoutGrid, Plus, Settings2 } from "lucide-react";
import { useHub } from "../../hub";
import { download, LinkRow } from "../../ui";
import skill from "../../../../skills/rig-hub/SKILL.md?raw";

export function Guide() {
  const { open } = useHub();
  return (
    <>
      <p>
        The hub refreshes machine data every five seconds. Workers connect outbound. Only the operator can enroll or
        revoke a client.
      </p>
      <LinkRow icon={Plus} onClick={() => open("Connect")}>
        Connect a machine or CLI
      </LinkRow>
      <LinkRow icon={LayoutGrid} onClick={() => open("Overview")}>
        Overview · Inspect fleet health
      </LinkRow>
      <LinkRow icon={Layers} onClick={() => open("Forge")}>
        Forge · Send a job
      </LinkRow>
      <LinkRow icon={Bot} onClick={() => open("Agents")}>
        Agents · Review a config change
      </LinkRow>
      <LinkRow icon={Settings2} onClick={() => open("Maintenance")}>
        Maintenance · Review reports and access
      </LinkRow>
      <div className="actions">
        <button type="button" className="action" onClick={() => download("SKILL.md", skill)}>
          <Download size={15} />
          Agent skill
        </button>
        <a className="action" download href="/rig-hub.cjs">
          <Download size={15} />
          CLI
        </a>
      </div>
    </>
  );
}
