import { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Check, X } from "lucide-react";
import { Copy, type Icon } from "./icons";

import { carryNotice, say, topDialog, useConnection, useHub } from "../hub";
import { clock } from "../features/time";
import { heir, takeOrigin, placeOf } from "./origin";

export { Badge, BadgeChooser, Glyph } from "./badge";

export function Meter({ value, max }: { value: number; max: number }) {
  return (
    <span className="meter" aria-hidden="true">
      {Array.from({ length: Math.min(max, 13) }, (_, i) => (
        <i key={i} className={i < value * Math.min(1, 13 / max) ? "filled" : ""} />
      ))}
    </span>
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
  tone,
}: {
  icon?: Icon;
  label: string;
  value: ReactNode;
  unit?: string;
  sub?: string;
  chart?: ReactNode;
  onClick?: () => void;
  /** The colour of the icon and the number, when the number itself is good or bad news. */
  tone?: string;
}) {
  const content = (
    <>
      <span className="metric-name" title={label}>
        {Icon && <Icon size={16} color={`var(--${tone ?? "blue"})`} />}
        <span className="tw:min-w-0 tw:truncate">{label}</span>
      </span>
      <span className="readout">
        <b className={tone}>{value}</b>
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

/** The base of every window over the page: focus goes in, stays in, and returns to where it came from. */
export function Dialog({
  className,
  titleId,
  shows,
  close,
  children,
}: {
  className: string;
  titleId: string;
  /** The ID of what it shows, which the entry that opens it names too. */
  shows?: string;
  close: () => void;
  children: ReactNode;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  const pressedBackdrop = useRef(false);
  // A layout effect cleans up while the dialog is still in the document. Only then does close() return focus to
  // the control that opened it.
  useLayoutEffect(() => {
    const dialog = ref.current!;
    takeOrigin(dialog);
    dialog.showModal();
    // After a reload a view can bring its own panel later than what was open over it. The document has them in order.
    for (const over of document.querySelectorAll<HTMLDialogElement>("dialog[open]")) {
      if (dialog.compareDocumentPosition(over) & Node.DOCUMENT_POSITION_FOLLOWING) {
        over.close();
        over.showModal();
      }
    }
    const top = topDialog() ?? dialog;
    (top.querySelector<HTMLElement>("[data-autofocus]") ?? top.querySelector("h2"))?.focus();
    carryNotice();
    return () => {
      dialog.close();
      carryNotice();
      const active = document.querySelector<HTMLElement>(":focus");
      if (active && !dialog.contains(active)) {
        // Chrome gives a field its focus back but not what is typed, until it gets the focus anew.
        if (active.matches("input")) {
          active.blur();
          active.focus({ preventScroll: true });
        }
        return;
      }
      // The opener is gone, or the dialog came from a link. Focus stays in the dialog underneath, or goes to the view.
      const below = topDialog();
      const near = heir(dialog);
      const target = near && near.closest("dialog") === (below ?? null) ? near : (below?.querySelector("button") ?? document.getElementById("content"));
      target?.focus({ preventScroll: true });
    };
  }, []);
  // Marks its entry in the list behind it, also when J and K go on. An entry can stand for another run after a while.
  useEffect(() => {
    const place = placeOf(ref.current!);
    place?.toggleAttribute("data-marked", true);
    return () => void place?.toggleAttribute("data-marked", false);
  }, [children, shows]);
  return (
    <dialog
      ref={ref}
      aria-labelledby={titleId}
      data-shows={shows}
      className={className}
      onCancel={(e) => {
        e.preventDefault();
        close();
      }}
      onPointerDown={(e) => {
        // The safe area inside the dialog is padding, not the backdrop.
        const { left, right, top, bottom } = e.currentTarget.getBoundingClientRect();
        pressedBackdrop.current = e.target === e.currentTarget && (e.clientX < left || e.clientX >= right || e.clientY < top || e.clientY >= bottom);
      }}
      onClick={(e) => {
        // A drag that starts inside, such as selecting text, must not close the dialog when it ends outside.
        if (e.target === e.currentTarget && pressedBackdrop.current) {
          close();
        }
      }}
    >
      {children}
    </dialog>
  );
}

function CloseButton({ close }: { close: () => void }) {
  return (
    <button type="button" className="icon-btn" aria-label="Close" onClick={close}>
      <X size={19} />
    </button>
  );
}

/** A window in the middle of the page, for a form or a short task. */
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
  const titleId = useId();
  return (
    // Room for a footer that sticks to the bottom edge, so a control focused by keyboard is not scrolled under it.
    <Dialog className={`tw:scroll-pb-20 ${wide ? "wide" : ""}`} titleId={titleId} close={close}>
      <div className="modal-body">
        <div className="section-title">
          <h2 id={titleId} tabIndex={-1}>
            {title}
          </h2>
          <CloseButton close={close} />
        </div>
        {children}
      </div>
    </Dialog>
  );
}

/** Says in a panel what the page behind it says too, because the panel can cover the page. */
function StaleNote() {
  const { stale } = useConnection();
  const { real } = useHub();
  return (
    stale &&
    real && (
      <p className="notice" role="status">
        The hub is not answering. This data is from {clock(real.at)}.
      </p>
    )
  );
}

/** A panel along the right edge, for the details of one thing while the page it came from stays in view. */
export function Sheet({
  title,
  lead,
  status,
  about,
  tools,
  footer,
  children,
  close,
  shows,
  wide = false,
}: {
  title: string;
  /** A picture before the title. */
  lead?: ReactNode;
  status?: ReactNode;
  about?: ReactNode;
  tools?: ReactNode;
  footer?: ReactNode;
  children: ReactNode;
  close: () => void;
  shows?: string;
  wide?: boolean;
}) {
  const titleId = useId();
  return (
    <Dialog className={wide ? "sheet wide" : "sheet"} titleId={titleId} shows={shows} close={close}>
      <header>
        {lead}
        <div>
          <span className="sheet-title">
            <h2 id={titleId} tabIndex={-1}>
              {title}
            </h2>
            {status}
          </span>
          {about && <small>{about}</small>}
        </div>
        {tools}
        <CloseButton close={close} />
      </header>
      <div className="sheet-body">
        <StaleNote />
        {children}
      </div>
      {footer && <footer>{footer}</footer>}
    </Dialog>
  );
}

/** A state in its own colour, for a title or a list. */
export function Pill({ tone, children }: { tone: string; children: ReactNode }) {
  return (
    <span className={`pill ${tone}`}>
      <i className="dot" />
      {children}
    </span>
  );
}

/** One figure of a row of figures: what it is, its value and a note under it. */
export function Fact({ name, note, tone = "", children }: { name: string; note?: ReactNode; tone?: string; children: ReactNode }) {
  return (
    <div>
      <span>{name}</span>
      <strong className={tone}>{children}</strong>
      {note && <small>{note}</small>}
    </div>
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

/** Copies `text` and says so for two seconds. A page the browser keeps from the clipboard shows no button. */
export function CopyButton({
  text,
  label,
  shown = false,
  className = "icon-btn",
  shortcut,
}: {
  text: string;
  label: string;
  /** Write the label next to the icon instead of only naming the button with it. */
  shown?: boolean;
  className?: string;
  /** The key that presses it while its panel is open. */
  shortcut?: string;
}) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) {
      return;
    }
    const timer = setTimeout(() => setCopied(false), 2000);
    return () => clearTimeout(timer);
  }, [copied]);
  if (!navigator.clipboard) {
    return null;
  }
  const name = copied ? "Copied" : label;
  return (
    <button
      type="button"
      className={className}
      data-key={shortcut}
      aria-label={shown ? undefined : name}
      onClick={({ detail }) => void navigator.clipboard.writeText(text).then(() => {
        setCopied(true);
        // Its key works from anywhere in the panel, also where the button is out of sight.
        if (shortcut && !detail) {
          say("Copied for an agent");
        }
      }, () => say("The browser blocked the copy", true))}
    >
      {copied ? <Check size={15} /> : <Copy size={15} />}
      {shown && name}
    </button>
  );
}

/** A command or config block to paste elsewhere, with a button that copies it. */
export function Code({ children, className = "" }: { children: string; className?: string }) {
  return (
    <div className={`code ${className}`}>
      <pre>{children}</pre>
      <CopyButton text={children} label="Copy" />
    </div>
  );
}

export function download(name: string, text: string) {
  const link = document.createElement("a");
  link.href = URL.createObjectURL(new Blob([text], { type: "text/plain;charset=utf-8" }));
  link.download = name;
  link.click();
  setTimeout(() => URL.revokeObjectURL(link.href), 1000);
}

/**
 * A button for what cannot be taken back. The first press asks, and only a second one acts. It asks until Escape,
 * "Keep as is" or until the focus goes elsewhere. A held key or a double click is one press.
 */
export function Twice({ ask, act, busy, className, children, label }: {
  ask: string;
  act: () => void;
  busy: boolean;
  className: string;
  children: string;
  label: string;
}) {
  const [asked, setAsked] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  return (
    <span
      className="twice"
      onBlur={(event) => !event.currentTarget.contains(event.relatedTarget) && setAsked(false)}
      onKeyDown={(event) => {
        if (asked && event.key === "Escape") {
          // It takes back the question and leaves the panel open.
          event.preventDefault();
          setAsked(false);
          button.current?.focus();
        }
      }}
    >
      {asked && (
        <button
          type="button"
          className="quiet"
          onClick={(event) => {
            // The second half of a double click on the button it replaced.
            if (event.detail > 1) {
              return;
            }
            setAsked(false);
            button.current?.focus();
          }}
        >
          Keep as is
        </button>
      )}
      <button
        ref={button}
        type="button"
        className={className}
        data-asked={asked || undefined}
        aria-label={asked ? ask : label}
        aria-disabled={busy}
        onKeyDown={(event) => event.repeat && event.preventDefault()}
        onClick={(event) => {
          if (busy || event.detail > 1) {
            return;
          }
          setAsked(!asked);
          if (asked) {
            act();
          } else {
            // Safari gives a pressed button no focus, and without it neither Escape nor a press elsewhere takes the question back.
            button.current?.focus();
          }
        }}
      >
        {asked ? ask : children}
      </button>
    </span>
  );
}
