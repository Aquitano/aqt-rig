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

type Plot = (x: number, y: number) => void;

/** Plot once around the center of the machine list's 43 × 29 pixel interior. */
function engraving(opacity: number, draw: (plot: Plot) => void) {
  const pixels = new Set<string>();
  draw((x, y) => {
    const col = Math.round(x) + 21;
    const row = Math.round(y) + 14;
    if (col >= 0 && col < 43 && row >= 0 && row < 29) {
      pixels.add(`M${col} ${row}h1v1h-1Z`);
    }
  });
  return { opacity, d: [...pixels].join("") };
}

function pattern(opacity: number, filled: (x: number, y: number) => boolean) {
  return engraving(opacity, (plot) => {
    for (let y = -14; y <= 14; y++) {
      for (let x = -21; x <= 21; x++) {
        if (filled(x, y)) {
          plot(x, y);
        }
      }
    }
  });
}

const engravings: Record<Sigil, ReturnType<typeof engraving>> = {
  Peak: pattern(0.195, (x, y) => (y - Math.floor(Math.abs(x) * 0.75)) % 5 === 0),
  Tide: pattern(0.18, (x, y) => (y - Math.round(1.7 * Math.sin(x / 3.5))) % 5 === 0),
  Pine: pattern(0.154, (x, y) => (y - Math.floor(Math.abs(x) / 2)) % 4 === 0 || (x + Math.round(y / 5)) % 8 === 0),
  Dome: pattern(0.188, (x, y) => {
    const horizon = x < -10 ? 1 : x < -1 ? 0 : x < 13 ? -1 : 0;
    return (y - horizon) % 4 === 0;
  }),
  Flare: engraving(0.22, (plot) => {
    for (let i = 0; i < 28; i++) {
      const angle = (Math.PI * i) / 14;
      const x = Math.cos(angle);
      const y = Math.sin(angle);
      for (let step = 0; step <= 21; step++) {
        const radius = step / Math.max(Math.abs(x), Math.abs(y));
        plot(x * radius, y * radius);
      }
    }
  }),
  Hex: pattern(0.2, (x, y) => {
    const side = Math.abs(x);
    const height = Math.abs(y);
    return [5, 9, 13, 17, 21].some((r) =>
      side === r ? height <= Math.floor(r / 2) : side < r && height === r - Math.floor(side / 2),
    );
  }),
  Crescent: engraving(0.155, (plot) => {
    for (let radius = 3; radius <= 36; radius += 4.5) {
      for (let i = 0; i < 700; i++) {
        const angle = (i / 350) * Math.PI;
        const x = 1.5 * radius * Math.cos(angle);
        const y = 0.63 * radius * Math.sin(angle);
        plot(0.847 * x + 0.53 * y, -0.53 * x + 0.847 * y);
      }
    }
  }),
  Grid: pattern(0.2, (x, y) => {
    const offset = Math.round(Math.abs(y) * 0.75);
    return (x + offset) % 6 === 0 || (x - offset) % 6 === 0;
  }),
  Diamond: pattern(0.19, (x, y) => (Math.abs(x) + Math.abs(y)) % 4 === 0),
  Steps: engraving(0.21, (plot) => {
    for (let i = -4; i <= 4; i++) {
      for (let y = -14; y <= 14; y++) {
        plot(5 * i + 1 - Math.max(0, Math.min(3, y + 2 * i + 1)), y);
      }
    }
  }),
};

export function Glyph({ choice, small = false }: { choice: BadgeChoice; small?: boolean }) {
  const name = sigils[choice.icon];
  const { opacity, d } = engravings[name];
  return (
    <span aria-hidden="true" className={small ? "sigil" : "badge"} style={{ color: colors[choice.color].value }}>
      {!small && (
        <svg
          className="engraving"
          viewBox="0 0 43 29"
          preserveAspectRatio="xMidYMid slice"
          shapeRendering="crispEdges"
          opacity={opacity}
        >
          <path fill="currentColor" d={d} />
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
          <span id={id + key} className="tw:text-(length:--fs-s) tw:text-muted">
            {label}
          </span>
          <div
            role="radiogroup"
            aria-labelledby={id + key}
            className="tw:grid tw:grid-cols-5 tw:gap-1 tw:min-[440px]:pointer-fine:grid-cols-10"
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
          className="tw:text-(length:--fs-s) tw:text-blue tw:whitespace-nowrap"
          disabled={disabled || !value}
          onClick={() => onChange(null)}
        >
          Reset to Auto
        </button>
      </div>
    </div>
  );
}
