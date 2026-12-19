import { Code } from "../../ui";

export function Unavailable({ name, error }: { name: "Turnstash" | "CLIProxyAPI"; error?: string }) {
  const turnstash = name === "Turnstash";
  return (
    <section className="unavailable">
      <h2>
        {name} {error ? "could not refresh" : "is not connected"}
      </h2>
      <p>
        {error ??
          `Set the ${turnstash ? "turnstash" : "router"} section of the hub settings and restart the service.`}
      </p>
      <Code>
        {JSON.stringify(
          turnstash
            ? { turnstash: { url: "https://turnstash.example", tokenFile: "/run/secrets/turnstash" } }
            : { router: { url: "https://proxy.example", keyFile: "/run/secrets/router" } },
          null,
          2,
        )}
      </Code>
      <p>
        {turnstash
          ? "The hub reads aggregated usage and session metadata, excluding titles and message content."
          : "The hub reads the model list and measures response time. Give it a model API key if required."}
      </p>
    </section>
  );
}
