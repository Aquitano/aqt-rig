import { useId, useLayoutEffect, useRef, type ReactNode } from "react";
import { ChevronRight, X, type LucideIcon } from "lucide-react";

export { Badge, BadgeChooser, Glyph } from "./badge";

export function Mark() {
  return (
    <svg className="mark" viewBox="0 0 32 34" fill="none" aria-hidden="true">
      <g stroke="currentColor" strokeWidth="1.7" strokeLinejoin="round">
        <path d="M2 10 16 2l14 8-14 8z" />
        {[15, 20, 25].map((y) => (
          <path key={y} d={`M2 ${y}l14 7 14-7`} />
        ))}
      </g>
      <path d="m11 10 5-2.8 5 2.8-5 2.8z" fill="#ecb45c" />
    </svg>
  );
}

export function Stacks() {
  return (
    <div className="stacks" aria-hidden="true">
      {[0.32, 0.68, 0.48, 0.68, 0.32].map((opacity, i) => (
        <svg key={i} viewBox="0 0 126 114" fill="none" opacity={opacity}>
          <g transform={`translate(63 ${i % 2 ? 33 : 51})`} stroke="currentColor">
            <path d="M-60-30 0 0l60-30 M-60 30 0 0l60 30" strokeOpacity=".27" />
            {Array.from({ length: 8 }, (_, layer) => (
              <path
                key={layer}
                d={`M-44 ${layer * 4.5}l44-22 44 22-44 22z`}
                strokeOpacity={0.95 - layer * 0.095}
              />
            ))}
            <path d="M-10 0 0-5 10 0 0 5z" fill="var(--amber)" stroke="none" />
          </g>
        </svg>
      ))}
    </div>
  );
}

export function Meter({ value, max }: { value: number; max: number }) {
  return (
    <span className="meter" aria-hidden="true">
      {Array.from({ length: Math.min(max, 13) }, (_, i) => (
        <i key={i} className={i < value * Math.min(1, 13 / max) ? "filled" : ""} />
      ))}
    </span>
  );
}

export function Gauge({ value }: { value: number }) {
  return (
    <svg className="gauge" viewBox="0 0 40 40" fill="none" aria-hidden="true">
      <circle cx="20" cy="20" r="16" stroke="var(--track)" strokeWidth="3.6" />
      <circle
        cx="20"
        cy="20"
        r="16"
        stroke="var(--blue)"
        strokeWidth="3.6"
        transform="rotate(-90 20 20)"
        pathLength="100"
        strokeDasharray={`${value * 100} 100`}
      />
    </svg>
  );
}

export function Metric({
  icon: Icon,
  label,
  value,
  unit,
  sub,
  chart,
  onClick,
  color,
}: {
  icon?: LucideIcon;
  label: string;
  value: ReactNode;
  unit?: string;
  sub?: string;
  chart?: ReactNode;
  onClick?: () => void;
  color?: string;
}) {
  const content = (
    <>
      <span className="metric-name" title={label}>
        {Icon && <Icon size={16} color={color ?? "var(--blue)"} />}
        <span className="tw:min-w-0 tw:truncate">{label}</span>
      </span>
      <span className="readout">
        <b>{value}</b>
        {unit && <span>{unit}</span>}
        {chart}
      </span>
      {sub && <span className="metric-note">{sub}</span>}
    </>
  );
  return onClick ? (
    <button type="button" className="metric" onClick={onClick}>
      {content}
    </button>
  ) : (
    <div className="metric">{content}</div>
  );
}

export function Tabs<T extends string>({
  choices,
  value,
  onChange,
  label,
  disabled = false,
}: {
  choices: ReadonlyArray<T>;
  value: T;
  onChange: (choice: T) => void;
  label: string;
  disabled?: boolean;
}) {
  return (
    <div className="tabs" role="group" aria-label={label}>
      {choices.map((choice) => (
        <button
          type="button"
          disabled={disabled}
          aria-pressed={choice === value}
          onClick={() => onChange(choice)}
          key={choice}
        >
          {choice}
        </button>
      ))}
    </div>
  );
}

export function Modal({
  title,
  children,
  close,
  wide = false,
}: {
  title: string;
  children: ReactNode;
  close: () => void;
  wide?: boolean;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  const pressedBackdrop = useRef(false);
  const titleId = useId();
  // A layout effect cleans up while the dialog is still in the document. Only then does close() return focus to
  // the control that opened it.
  useLayoutEffect(() => {
    const dialog = ref.current!;
    dialog.showModal();
    dialog.querySelector<HTMLElement>("[data-autofocus]")?.focus();
    return () => {
      dialog.close();
      const active = document.activeElement;
      if (active && active !== document.body && !dialog.contains(active)) {
        return;
      }
      // The opener is gone, or the dialog came from a link. Focus stays in the dialog underneath, or goes to the view.
      const below = [...document.querySelectorAll("dialog[open]")].at(-1);
      const target = below?.querySelector("button") ?? document.getElementById("content");
      target?.focus({ preventScroll: true });
    };
  }, []);
  return (
    <dialog
      ref={ref}
      aria-labelledby={titleId}
      // Room for a footer that sticks to the bottom edge, so a control focused by keyboard is not scrolled under it.
      className={`tw:scroll-pb-20 ${wide ? "wide" : ""}`}
      onCancel={(e) => {
        e.preventDefault();
        close();
      }}
      onPointerDown={(e) => {
        pressedBackdrop.current = e.target === e.currentTarget;
      }}
      onClick={(e) => {
        // A drag that starts inside, such as selecting text, must not close the dialog when it ends outside.
        if (e.target === e.currentTarget && pressedBackdrop.current) {
          close();
        }
      }}
    >
      <div className="modal-body">
        <div className="section-title">
          <h2 id={titleId}>{title}</h2>
          <button type="button" className="icon-btn" aria-label="Close" onClick={close}>
            <X size={19} />
          </button>
        </div>
        {children}
      </div>
    </dialog>
  );
}

export function Detail({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div className="detail">
      <span>{name}</span>
      <strong>{children}</strong>
    </div>
  );
}

export function LinkRow({
  icon: Icon,
  children,
  onClick,
}: {
  icon: LucideIcon;
  children: ReactNode;
  onClick: () => void;
}) {
  return (
    <button type="button" className="link-row" onClick={onClick}>
      <Icon size={15} />
      <span>{children}</span>
      <ChevronRight size={14} />
    </button>
  );
}

export function download(name: string, text: string) {
  const link = document.createElement("a");
  link.href = URL.createObjectURL(new Blob([text], { type: "text/plain;charset=utf-8" }));
  link.download = name;
  link.click();
  setTimeout(() => URL.revokeObjectURL(link.href), 1000);
}
