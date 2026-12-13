import { Bot, Download, Layers, LayoutGrid, Plus, Settings2 } from "lucide-react";
import { live, useHub } from "../../hub";
import { download, LinkRow } from "../../ui";
import skill from "../../../../skills/rig-hub/SKILL.md?raw";

export function Guide() {
  const { open } = useHub();
  return (
    <>
      <p>
        {live
          ? "The hub refreshes machine data every five seconds. Workers connect outbound. Only the operator can enroll or revoke a client."
          : "This sample uses two Linux servers, two MacBooks and a Windows desktop. Jobs run in this tab. The editor can export a Git patch. Reload to reset the sample."}
      </p>
      {live && (
        <LinkRow icon={Plus} onClick={() => open("Connect")}>
          Connect a machine or CLI
        </LinkRow>
      )}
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
        {live && (
          <a className="action" href="/demo" target="_blank" rel="noreferrer">
            Sample fleet
          </a>
        )}
        <button type="button" className="action" onClick={() => download("SKILL.md", skill)}>
          <Download size={15} />
          Agent skill
        </button>
        {live && (
          <a className="action" download href="/rig-hub.cjs">
            <Download size={15} />
            CLI
          </a>
        )}
      </div>
    </>
  );
}
