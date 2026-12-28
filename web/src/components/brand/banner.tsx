import { useRef, type ReactNode } from "react";
import { useLocation } from "react-router";

import { Call } from "@/components/brand/call";
import { sectionFor } from "@/lib/section";
import type { Tincture } from "@/lib/status";
import type { LucideIcon } from "lucide-react";

/** A section's shield: its icon charged on the section's tincture. Decorative. */
export function Escutcheon({ icon: Icon, tincture, className = "" }: { icon: LucideIcon; tincture: Tincture; className?: string }) {
  return (
    <span className={`escutcheon t-${tincture} ${className}`} aria-hidden="true">
      <svg viewBox="0 0 56 64" className="field">
        <path className="base" d="M2 2H54V32C54 48 41 57 28 62C15 57 2 48 2 32Z" />
        <path className="chief" d="M2 2H54V13H2Z" />
        <path className="rim" d="M5.5 5.5H50.5V32C50.5 45.5 39.5 53.6 28 58.2C16.5 53.6 5.5 45.5 5.5 32Z" />
      </svg>
      <Icon className="charge" strokeWidth={1.75} />
    </span>
  );
}

/**
 * Every page's header: the section's shield and tincture, the call sounding
 * across the field, and the section's line of partition as its lower edge.
 */
export function PageHead({ title, sub, actions, eyebrow }: { title: ReactNode; sub?: ReactNode; actions?: ReactNode; eyebrow?: ReactNode }) {
  const section = sectionFor(useLocation().pathname);
  const bell = useRef<HTMLSpanElement>(null);
  return (
    <header className={`banner t-${section.tincture} line-${section.line}`} data-section={section.key}>
      <div className="banner-field" aria-hidden="true">
        <span ref={bell} className="banner-bell" />
        <Call bell={bell} mode="still" wave={38} spread={0.72} clear={10} />
      </div>
      <div className="page-head">
        {section.icon && <Escutcheon icon={section.icon} tincture={section.tincture} />}
        <div className="min-w-0">
          {eyebrow && <div className="eyebrow-st">{eyebrow}</div>}
          <h1>{title}</h1>
          {sub && <div className="sub">{sub}</div>}
        </div>
        {actions && <div className="actions">{actions}</div>}
      </div>
    </header>
  );
}
