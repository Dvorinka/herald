import { useId, type ComponentProps, type ReactNode } from "react";

import { blazonFor, nameHash } from "@/lib/blazon";
import { statusOf, type Shape } from "@/lib/status";

const RING = <circle cx="6" cy="6" r="4.25" fill="none" stroke="currentColor" strokeWidth="1.5" />;
const SHAPES: Record<Shape, ReactNode> = {
  ring: RING,
  "ring-dashed": <circle cx="6" cy="6" r="4.25" fill="none" stroke="currentColor" strokeWidth="1.5" strokeDasharray="2.35 2.1" />,
  half: <>{RING}<path d="M6 1.75A4.25 4.25 0 0 0 6 10.25Z" fill="currentColor" /></>,
  "ring-dot": <>{RING}<circle cx="6" cy="6" r="1.75" fill="currentColor" /></>,
  dot: <circle cx="6" cy="6" r="5" fill="currentColor" />,
  triangle: <path d="M6 1.6 10.8 10.2H1.2Z" fill="currentColor" stroke="currentColor" strokeWidth="1.2" strokeLinejoin="round" />,
  square: <rect x="1.5" y="1.5" width="9" height="9" rx="1.6" fill="currentColor" />,
  diamond: <rect x="2.3" y="2.3" width="7.4" height="7.4" rx="1.2" transform="rotate(45 6 6)" fill="currentColor" />,
  cross: <path d="M2.6 2.6 9.4 9.4M9.4 2.6 2.6 9.4" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" />,
  slash: <>{RING}<path d="M3.2 8.8 8.8 3.2" stroke="currentColor" strokeWidth="1.5" /></>,
};

/** A status mark: shape + tincture, with an accessible name. */
export function Mark({ status, label, className = "" }: { status: string; label?: string; className?: string }) {
  const s = statusOf(status);
  return (
    // An empty label means the word sits next to the mark; hide the shape instead of announcing an unnamed image.
    <svg className={`mark t-${s.tincture} ${className}`} viewBox="0 0 12 12" {...(label === "" ? { "aria-hidden": true } : { role: "img", "aria-label": label ?? s.label })}>
      {SHAPES[s.shape]}
    </svg>
  );
}

/** Mark + word. Status is never colour alone. */
export function Status({ status, children }: { status: string; children?: ReactNode }) {
  const s = statusOf(status);
  return (
    <span className={`st t-${s.tincture}`}>
      <Mark status={status} label="" />
      <span>{children ?? s.label}</span>
    </span>
  );
}

/** The project's coat of arms (system.md section 5). Decorative: the name sits next to it. */
export function Blazon({ name, className = "" }: { name: string; className?: string }) {
  const id = useId().replace(/:/g, "");
  const { path, hatched } = blazonFor(name);
  const shield = "M1.5 1.5H22.5V13C22.5 21 17 26 12 28.5C7 26 1.5 21 1.5 13Z";
  return (
    <span className={`blazon ${className}`} aria-hidden="true" data-testid="blazon">
      <svg viewBox="0 0 24 30">
        <defs>
          <clipPath id={`${id}c`}>
            <path d={shield} />
          </clipPath>
          {hatched && (
            <pattern id={`${id}p`} width="3" height="3" patternUnits="userSpaceOnUse">
              <path d="M0 .5H3M.5 0V3" stroke="currentColor" strokeWidth=".7" />
            </pattern>
          )}
        </defs>
        <path d={shield} fill="var(--bg)" />
        <g clipPath={`url(#${id}c)`}>
          <path d={path} fill={hatched ? `url(#${id}p)` : "currentColor"} />
        </g>
        <path d={shield} fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinejoin="round" />
      </svg>
    </span>
  );
}

const ARMS_TINCTURES = ["azure", "vert", "or", "purpure", "sable"] as const;

/** A record's arms in a list: the same blazon, tinctured by its name. Never gules, which means failure. */
export function Arms({ name }: { name: string }) {
  return (
    <span className={`arms t-${ARMS_TINCTURES[(nameHash(name) >>> 4) % ARMS_TINCTURES.length] ?? "sable"}`}>
      <Blazon name={name} />
    </span>
  );
}

/** The herald glyph (assets/icon.svg), drawn in currentColor: ink or paper. */
export function Glyph({ className = "", ...rest }: ComponentProps<"svg">) {
  return (
    <svg viewBox="0 0 512 512" className={className} aria-hidden="true" {...rest}>
      <g fill="currentColor" transform="rotate(-9 256 256)">
        <path d="M148 252L274 252L274 352L211 294L148 352Z" />
        <rect x="64" y="218" width="234" height="40" rx="20" />
        <path d="M290 219C348.5 215.44 391.4 186.8 420 174Q432.8 238 420 302C391.4 289.2 348.5 260.56 290 257Z" />
      </g>
    </svg>
  );
}

/** Empty states: the mark at rest, its call drawn as dashed arcs that have not sounded yet. */
export function QuietTrumpet() {
  return (
    <div className="quiet-trumpet" aria-hidden="true">
      <Glyph className="herald-glyph-svg" />
      <svg viewBox="0 0 108 88" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeDasharray="2 6">
        <path d="M14 28a22 22 0 0 1 0 28" />
        <path d="M30 18a38 38 0 0 1 0 48" />
        <path d="M48 8a56 56 0 0 1 0 68" />
      </svg>
    </div>
  );
}

/** key=value tags fly as swallowtail pennants. */
export function Pennant({ k, v }: { k: string; v: string }) {
  return (
    <span className="tag">
      {k}=<b>{v}</b>
    </span>
  );
}

export function Kbd({ children }: { children: ReactNode }) {
  return <kbd className="kbd">{children}</kbd>;
}
