import { useEffect, useId, useRef, type ReactNode } from "react";
import { ChevronRight, X, type LucideIcon } from "lucide-react";
import { sampleMachines, type Device } from "./fleet";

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

function Sigil({ name }: { name: string }) {
  switch (name) {
    case "Atlas":
      return <path fill="currentColor" d="M3 16 10.2 3h3.5L6.4 16l2 3h9.2L16 22H6.6zM15 4l7 12H10l1.9-3h4.8l-3.5-6z" />;
    case "Haven":
      return (
        <>
          <circle cx="12" cy="12" r="9" fill="currentColor" />
          <path d="M3 13q3-4 8-2t10-2M4 17q4-4 8-2t9-2" stroke="var(--badge-ink)" strokeWidth="2" fill="none" />
        </>
      );
    case "Juniper":
      return (
        <path
          fill="currentColor"
          d="m12 2 4.5 6L12 6 7.5 8zM8 9.5 12 8l4 1.5 3 4.2-7-2.5-7 2.5zM5 15l7-2 7 2 3.5 5.2L12 17 1.5 20.2zM11 18.5h2v3h-2z"
        />
      );
    case "Selene":
      return <path fill="currentColor" d="M3 13a9 9 0 0 1 18 0zM1 14.5h22v1.7H1zM4 18h16v1.3H4zM8 21h8v1H8z" />;
    default:
      return (
        <path
          fill="currentColor"
          fillRule="evenodd"
          d="m12 0 1.9 7.3 5.6-3.5-2.6 6.1L24 12l-7.1 2.1 2.6 6.1-5.6-3.5L12 24l-1.9-7.3-5.6 3.5 2.6-6.1L0 12l7.1-2.1-2.6-6.1 5.6 3.5ZM10 12a2 2 0 1 0 4 0 2 2 0 0 0-4 0"
        />
      );
  }
}

export function Badge({ machine, small = false }: { machine: Device; small?: boolean }) {
  return (
    <span aria-hidden="true" className={small ? "sigil" : "badge"} style={{ color: machine.accent }}>
      <svg viewBox="0 0 24 24" fill="none">
        <Sigil name={sampleMachines.find((m) => m.accent === machine.accent)?.name ?? machine.name} />
      </svg>
    </span>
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
      <span className="metric-name">
        {Icon && <Icon size={16} color={color ?? "var(--blue)"} />}
        {label}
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
    <button className="metric" onClick={onClick}>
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
}: {
  choices: readonly T[];
  value: T;
  onChange: (choice: T) => void;
  label: string;
}) {
  return (
    <div className="tabs" role="group" aria-label={label}>
      {choices.map((choice) => (
        <button aria-pressed={choice === value} onClick={() => onChange(choice)} key={choice}>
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
  const titleId = useId();
  useEffect(() => {
    const dialog = ref.current!;
    dialog.showModal();
    return () => dialog.close();
  }, []);
  return (
    <dialog
      ref={ref}
      aria-labelledby={titleId}
      className={wide ? "wide" : ""}
      onCancel={(e) => {
        e.preventDefault();
        close();
      }}
      onClick={(e) => {
        if (e.target === e.currentTarget) close();
      }}
    >
      <div className="modal-body">
        <div className="section-title">
          <h2 id={titleId}>{title}</h2>
          <button className="icon-btn" aria-label="Close" onClick={close}>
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
    <button className="link-row" onClick={onClick}>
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
