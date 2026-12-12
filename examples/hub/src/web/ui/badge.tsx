import { useId } from "react";
import type { BadgeChoice } from "../../contract";
import type { Device } from "../../domain/fleet";
import { colors, sigils, type Sigil } from "../../domain/identity";

function Shape({ name }: { name: Sigil }) {
  switch (name) {
    case "Peak":
      return <path fill="currentColor" d="M3 16 10.2 3h3.5L6.4 16l2 3h9.2L16 22H6.6zM15 4l7 12H10l1.9-3h4.8l-3.5-6z" />;
    case "Tide":
      return (
        <>
          <circle cx="12" cy="12" r="9" fill="currentColor" />
          <path d="M3 13q3-4 8-2t10-2M4 17q4-4 8-2t9-2" stroke="var(--badge-ink)" strokeWidth="2" fill="none" />
        </>
      );
    case "Pine":
      return (
        <path
          fill="currentColor"
          d="m12 2 4.5 6L12 6 7.5 8zM8 9.5 12 8l4 1.5 3 4.2-7-2.5-7 2.5zM5 15l7-2 7 2 3.5 5.2L12 17 1.5 20.2zM11 18.5h2v3h-2z"
        />
      );
    case "Dome":
      return <path fill="currentColor" d="M3 13a9 9 0 0 1 18 0zM1 14.5h22v1.7H1zM4 18h16v1.3H4zM8 21h8v1H8z" />;
    case "Flare":
      return (
        <path
          fill="currentColor"
          fillRule="evenodd"
          d="m12 0 1.9 7.3 5.6-3.5-2.6 6.1L24 12l-7.1 2.1 2.6 6.1-5.6-3.5L12 24l-1.9-7.3-5.6 3.5 2.6-6.1L0 12l7.1-2.1-2.6-6.1 5.6 3.5ZM10 12a2 2 0 1 0 4 0 2 2 0 0 0-4 0"
        />
      );
    case "Hex":
      return (
        <path
          fill="currentColor"
          fillRule="evenodd"
          d="M12 1.5 21.1 6.75v10.5L12 22.5l-9.1-5.25V6.75zM12 7.2 7.85 9.6v4.8L12 16.8l4.15-2.4V9.6z"
        />
      );
    case "Crescent":
      return <path fill="currentColor" d="M20.6 14.9A9.3 9.3 0 1 1 9.1 3.4a9 9 0 0 0 11.5 11.5z" />;
    case "Grid":
      return (
        <>
          <path fill="currentColor" d="M3 3h8v8H3zM13 13h8v8h-8z" />
          <circle cx="17" cy="7" r="4" fill="currentColor" />
          <circle cx="7" cy="17" r="4" fill="currentColor" />
        </>
      );
    case "Diamond":
      return <path fill="currentColor" d="M12 2 21.5 11h-19zM2.5 13h19L12 22z" />;
    case "Steps":
      return <path fill="currentColor" d="M3 14h4.5v7H3zM9.75 8.5h4.5V21h-4.5zM16.5 3H21v18h-4.5z" />;
  }
}

export function Glyph({ choice, small = false }: { choice: BadgeChoice; small?: boolean }) {
  return (
    <span aria-hidden="true" className={small ? "sigil" : "badge"} style={{ color: colors[choice.color].value }}>
      <svg viewBox="0 0 24 24" fill="none">
        <Shape name={sigils[choice.icon]} />
      </svg>
    </span>
  );
}

export function Badge({ machine, small = false }: { machine: Device; small?: boolean }) {
  return <Glyph choice={machine.badge} small={small} />;
}

/** `auto` is what the machine gets with no choice. `value` is the operator's choice, or null for Auto. */
export function BadgeChooser({
  auto,
  value,
  onChange,
  disabled = false,
}: {
  auto: BadgeChoice;
  value: BadgeChoice | null;
  onChange: (choice: BadgeChoice | null) => void;
  disabled?: boolean;
}) {
  const id = useId();
  const shown = value ?? auto;
  const rows = [
    { key: "icon", label: "Icon", names: sigils },
    { key: "color", label: "Color", names: colors.map((c) => c.name) },
  ] as const;
  return (
    <div className="chooser tw:grid tw:gap-x-3 tw:gap-y-1.5 tw:py-3 tw:border-y tw:border-line tw:sm:grid-cols-[3.25rem_minmax(0,1fr)] tw:sm:items-center">
      {rows.map(({ key, label, names }) => (
        <div key={key} className="tw:contents">
          <span id={id + key} className="tw:text-[13px] tw:text-muted">
            {label}
          </span>
          <div
            role="radiogroup"
            aria-labelledby={id + key}
            className="tw:grid tw:grid-cols-5 tw:gap-1 tw:min-[440px]:grid-cols-10"
          >
            {names.map((name, index) => (
              <label key={name} className="swatch" title={name}>
                <input
                  type="radio"
                  className="tw:sr-only"
                  name={id + key}
                  disabled={disabled}
                  checked={shown[key] === index}
                  onChange={() => onChange({ ...shown, [key]: index })}
                />
                <span className="tw:sr-only">{name}</span>
                {key === "icon" ? (
                  <Glyph small choice={{ icon: index, color: shown.color }} />
                ) : (
                  <span aria-hidden="true" className="sigil" style={{ color: colors[index].value }}>
                    <i />
                  </span>
                )}
              </label>
            ))}
          </div>
        </div>
      ))}
      <div className="tw:flex tw:items-center tw:justify-between tw:gap-3 tw:pt-1 tw:sm:col-start-2">
        <small>{value ? "Chosen here. The ID stays the same." : "Auto: derived from the ID."}</small>
        <button
          type="button"
          className="tw:text-[13px] tw:text-blue tw:whitespace-nowrap"
          disabled={disabled || !value}
          onClick={() => onChange(null)}
        >
          Reset to Auto
        </button>
      </div>
    </div>
  );
}
