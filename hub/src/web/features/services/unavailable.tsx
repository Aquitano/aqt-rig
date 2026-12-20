import { Link } from "@tanstack/react-router";
import { paths } from "../../hub";

export function Unavailable({ name, error }: { name: "Turnstash" | "CLIProxyAPI"; error?: string }) {
  return (
    <section className="unavailable">
      <h2>
        {name} {error ? "could not refresh" : "is not linked"}
      </h2>
      <p>
        {error && `${error} `}
        {error ? "Its settings are under " : "Link it under "}
        <Link className="tw:text-blue tw:underline" to={paths.Settings}>
          Settings
        </Link>
        .
      </p>
    </section>
  );
}
