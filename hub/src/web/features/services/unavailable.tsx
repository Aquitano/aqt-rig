import { Link } from "@tanstack/react-router";
import { paths } from "../../hub";
import { Layers } from "../../ui/brand";

export function Unavailable({ name, error }: { name: "Turnstash" | "CLIProxyAPI"; error?: string }) {
  return (
    <section className="unavailable">
      <Layers />
      <h2>
        {name} {error ? "could not refresh" : "is not linked"}
      </h2>
      <p>{error ?? "Add it to the hub’s settings file to see its readings here."}</p>
      <Link className="action" to={paths.Integrations}>
        Open Integrations
      </Link>
    </section>
  );
}
