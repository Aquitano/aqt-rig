import { useId } from "react";
import type { BadgeChoice } from "../../contract";
import type { Device } from "../../domain/fleet";
import { colors, sigils, type Sigil } from "../../domain/identity";

function Shape({ name }: { name: Sigil }) {
  switch (name) {
    case "Peak":
      return (
        <path
          fill="currentColor"
          d="M.6 20.25 10.4 3.1h3.25l2.1 3.7-2 3.55-1.7-3L4.8 20.25Zm6.45 0 10.2-17.16 6.1 10.55-2.1 3.55-4.1-7.15-5.95 10.21Zm6.55 0 3.5-6 3.45 6Z"
        />
      );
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
          d="m12 .9 5.4 7.6L12 6.3 6.6 8.5ZM5.7 11 12 8.35l6.3 2.7 2.95 4.3L12 11.6l-9.25 3.75Zm-2.1 6L12 13.6l8.4 3.4 2.55 4.2L13.5 18v4.6h-3V18l-9.45 3.2Z"
        />
      );
    case "Dome":
      return (
        <path fill="currentColor" d="M2.45 12a9.6 9.6 0 0 1 19.1 0ZM.5 13.9h23l-2.75 3h-17.5Zm4.5 5h14l-2.8 2.35H7.8Z" />
      );
    case "Flare":
      return (
        <path
          fill="currentColor"
          fillRule="evenodd"
          d="m12 .1 2.35 6.95 5.9-3.3-3.3 5.9L24 12l-7.05 2.35 3.3 5.9-5.9-3.3L12 23.9 9.65 16.95l-5.9 3.3 3.3-5.9L0 12l7.05-2.35-3.3-5.9 5.9 3.3Zm0 8.75L8.85 12 12 15.15 15.15 12Z"
        />
      );
    case "Hex":
      return (
        <>
          <path
            fill="currentColor"
            fillRule="evenodd"
            d="M12 .7 22 6.35v11.3L12 23.3 2 17.65V6.35ZM5 8v8l7 3.95L19 16V8l-7-3.95Z"
          />
          <path fill="currentColor" d="m12 6.7 4.65 2.65v5.3L12 17.3l-4.65-2.65v-5.3Z" />
        </>
      );
    case "Crescent":
      return (
        <path
          fill="currentColor"
          d="M11.5 1.8A10.25 10.25 0 1 0 22 14.85C11.3 18.9 5 8.9 11.5 1.8Zm6-.2 1.4 4.15L23 7.1l-4.1 1.35-1.4 4.1-1.4-4.1-4-1.35 4-1.35Z"
        />
      );
    case "Grid":
      return <path fill="currentColor" d="m12 .5 5 5-5 5-5-5ZM.5 12l5-5 5 5-5 5Zm13 0 5-5 5 5-5 5ZM12 13.5l5 5-5 5-5-5Z" />;
    case "Diamond":
      return (
        <path
          fill="currentColor"
          d="M1.1 9.4 6.2 3.7H10L7.5 9.4Zm8.65 0L12 3.7l2.25 5.7Zm6.75 0L14 3.7h3.8l5.1 5.7Zm-15.3 2h6.2l2.7 9.8zm8.3 0h5l-2.5 9.8zm7.1 0h6.2l-8.9 9.8z"
        />
      );
    case "Steps":
      return <path fill="currentColor" d="m1.5 13 5.4-2.9v10.8H1.5Zm7.8-4.1 5.4-2.8v14.8H9.3Zm7.8-4.1 5.4-2.9v19h-5.4Z" />;
  }
}

const tenth = (n: number) => Math.round(n * 10) / 10;
const repeat = (count: number, draw: (i: number) => string) =>
  Array.from({ length: count }, (_, i) => draw(i)).join("");
const around = (radius: number, degrees: number) => {
  const angle = (degrees * Math.PI) / 180;
  return `${tenth(32 + radius * Math.cos(angle))} ${tenth(21 + radius * Math.sin(angle))}`;
};
const ring = (sides: number, radius: number, turn = 0) =>
  `M${Array.from({ length: sides }, (_, i) => around(radius, turn + (i * 360) / sides)).join("L")}Z`;

/** The lines behind each icon, drawn on the 64 by 42 tile around its center (32, 21). */
const engravings: Record<Sigil, string> = {
  Peak: repeat(20, (i) => `M-8 ${tenth(4.5 * i - 2)}l40-30 40 30`),
  Tide: repeat(15, (i) => `M-4 ${tenth(3.9 * i - 2)}q7-6 18-3t18-1 18 2 20-3`),
  Pine: repeat(18, (i) => `M-5 ${tenth(4.1 * i - 3)}l37-19 37 19M${5 * i - 15} -3l-10 48`),
  Dome: repeat(13, (i) => `M-2 ${3.5 * i + 2}q19 1 32-2t36 2`),
  Flare: repeat(40, (i) => `M32 21L${around(40, 9 * i)}`),
  Hex: repeat(11, (i) => ring(6, 3.6 * i + 5, 30)),
  Crescent: repeat(11, (i) => {
    const width = tenth(3.7 * i + 6);
    const arc = `a${width} ${tenth(1.6 * i + 2)} -32 1 0 `;
    return `M${tenth(30 - width)} 26${arc}${tenth(2 * width)} -11${arc}${tenth(-2 * width)} 11`;
  }),
  Grid: repeat(22, (i) => `M${5 * i - 22} -2l-29 46M${5 * i - 22} -2l29 46`),
  Diamond: repeat(12, (i) => ring(4, 4 * i + 4)),
  Steps: repeat(20, (i) => `M${5 * i - 19} 43V${tenth(35 - 1.8 * i)}l4-3v-40`),
};

export function Glyph({ choice, small = false }: { choice: BadgeChoice; small?: boolean }) {
  const name = sigils[choice.icon];
  return (
    <span aria-hidden="true" className={small ? "sigil" : "badge"} style={{ color: colors[choice.color].value }}>
      {!small && (
        <svg
          className="engraving"
          viewBox="0 0 64 42"
          preserveAspectRatio="xMidYMid slice"
          fill="none"
          stroke="currentColor"
          strokeWidth=".85"
        >
          <path d={engravings[name]} />
        </svg>
      )}
      <svg viewBox="0 0 24 24" fill="none">
        <Shape name={name} />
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
