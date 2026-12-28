import { animate, m, useReducedMotion } from "motion/react";
import { useEffect, useId, useState, type CSSProperties, type ReactNode } from "react";

import { formatNumber } from "@/lib/format";
import { t, useLocale } from "@/lib/i18n";
import type { Tincture } from "@/lib/status";

import { Mark } from "./marks";

/** Tick gauge: 44 ticks in a half circle, the alert threshold as a long ink tick. */
export function Gauge({ value, max, threshold, label, children }: { value: number; max: number; threshold: number; label: string; children: ReactNode }) {
  const n = 44;
  const target = Math.max(0, Math.min(n, Math.floor((value / max) * (n - 1) + 1e-9) + 1));
  const reduce = useReducedMotion();
  const [swept, setSwept] = useState(0);
  useEffect(() => {
    if (reduce) return;
    const a = animate(0, target, { duration: (target * 12) / 1000, ease: "linear", onUpdate: (v) => setSwept(Math.round(v)) });
    return () => a.stop();
  }, [target, reduce]);
  const shown = reduce ? target : swept;
  const cx = 130, cy = 122, r1 = 92, r2 = 116;
  const ta = Math.PI * (1 - Math.min(1, threshold / max));
  return (
    <div className="gauge t-sable" role="img" aria-label={label}>
      <svg viewBox="0 0 260 130" aria-hidden="true">
        {Array.from({ length: n }, (_, k) => {
          const a = Math.PI * (1 - k / (n - 1));
          const c = Math.cos(a), s = Math.sin(a);
          return <line key={k} x1={cx + c * r1} y1={cy - s * r1} x2={cx + c * r2} y2={cy - s * r2} stroke={k < shown ? "currentColor" : "var(--bg-selected)"} strokeWidth="3" strokeLinecap="round" />;
        })}
        <line x1={cx + Math.cos(ta) * (r1 - 10)} y1={cy - Math.sin(ta) * (r1 - 10)} x2={cx + Math.cos(ta) * (r2 + 6)} y2={cy - Math.sin(ta) * (r2 + 6)} stroke="var(--fg)" strokeWidth="2" strokeLinecap="round" />
      </svg>
      <div className="read">{children}</div>
    </div>
  );
}

/** Seal: one segment per required item; done ones hatched, missing ones dashed. */
export function Seal({ of, done, tincture = "vert", size = 200, label, children }: { of: number; done: number; tincture?: Tincture; size?: number; label?: string; children?: ReactNode }) {
  useLocale();
  const id = useId().replace(/:/g, "");
  const c = 110, R = 104, r = 78, gap = 4;
  const pt = (rad: number, deg: number) => {
    const a = ((deg - 90) * Math.PI) / 180;
    return `${(c + rad * Math.cos(a)).toFixed(2)} ${(c + rad * Math.sin(a)).toFixed(2)}`;
  };
  return (
    <div className={`seal t-${tincture}${size <= 132 ? " seal-sm" : ""}`} style={{ width: size }} role="img" aria-label={label ?? t("{done} of {of} required records found", { done: formatNumber(done), of: formatNumber(of) })} data-testid="seal">
      <svg viewBox="0 0 220 220" aria-hidden="true">
        <defs>
          <pattern id={id} width="5" height="5" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
            <rect width="1.6" height="5" fill="currentColor" />
          </pattern>
        </defs>
        {Array.from({ length: of }, (_, k) => {
          const a0 = (k * 360) / of + gap / 2, a1 = ((k + 1) * 360) / of - gap / 2;
          const big = a1 - a0 > 180 ? 1 : 0;
          const d = `M${pt(R, a0)} A${R} ${R} 0 ${big} 1 ${pt(R, a1)} L${pt(r, a1)} A${r} ${r} 0 ${big} 0 ${pt(r, a0)} Z`;
          if (k >= done) return <path key={`m${k}`} d={d} fill="none" stroke="var(--border-strong)" strokeWidth="1.5" strokeDasharray="4 4" />;
          return (
            <m.g key={`d${k}`} initial={{ opacity: 0 }} animate={{ opacity: 1 }} transition={{ duration: 0.24, delay: k * 0.06 }}>
              <path d={d} style={{ fill: "color-mix(in oklab, currentColor 20%, var(--bg))" }} />
              <path d={d} fill={`url(#${id})`} />
            </m.g>
          );
        })}
      </svg>
      {children && <div className="read">{children}</div>}
    </div>
  );
}

export interface MeterPart {
  key: string;
  label: string;
  value: number;
  tincture: Tincture;
}

/** Parts of a whole: the expected outcome plain argent, exceptions carry their hatch. */
export function Meter({ parts, label, minPx = 4 }: { parts: MeterPart[]; label: string; minPx?: number }) {
  return (
    <div className="meter meter-lg" role="img" aria-label={label}>
      {parts.filter((p) => p.value > 0).map((p) => {
        const style: CSSProperties = { flex: `${p.value} 1 0%`, minWidth: p.tincture === "argent" ? undefined : minPx };
        return <i key={p.key} className={`tinct t-${p.tincture}`} style={style} />;
      })}
    </div>
  );
}

export function Swatch({ tincture }: { tincture: Tincture }) {
  return <i className={`swatch tinct t-${tincture}`} />;
}

/** One tick per interval or message, tincture per outcome. */
export function TickStrip({ ticks, label }: { ticks: { key: string; tincture: Tincture | "none"; title: string }[]; label: string }) {
  return (
    <div className="ticks" role="img" aria-label={label}>
      {ticks.map((tick) => (
        <i key={tick.key} className={`t-${tick.tincture}`} title={tick.title} />
      ))}
    </div>
  );
}

/** A plain-language diagnosis with the tincture's hatch as its edge. One per page. */
export function Notice({ tincture, status, title, children, actions }: { tincture: Tincture; status: string; title: string; children: ReactNode; actions?: ReactNode }) {
  return (
    <div className={`notice t-${tincture}`} role="status" data-testid="notice">
      <div className="title">
        <Mark status={status} label="" />
        {title}
      </div>
      <div className="text">{children}</div>
      {actions && <div className="actions">{actions}</div>}
    </div>
  );
}

export interface JourneyStep {
  key: string;
  label: string;
  meta?: string;
  status: string;
  state: "done" | "terminal" | "pending";
  tincture?: Tincture;
}

/** The pipeline as milestones on one line; the line draws in and nodes stamp, once. */
export function Journey({ steps, play }: { steps: JourneyStep[]; play: boolean }) {
  useLocale();
  const reduce = useReducedMotion();
  const animateIn = play && !reduce;
  const firstPending = steps.findIndex((s) => s.state === "pending");
  return (
    <ol className={animateIn ? "journey drawing" : "journey"} data-testid="journey">
      {steps.map((s, i) => {
        const cls = ["jstep", s.state === "pending" ? "pending" : "", s.state === "terminal" ? `terminal t-${s.tincture ?? "gules"}` : "", i === firstPending - 1 ? "before-pending" : ""].join(" ");
        return (
          <li key={s.key} className={cls}>
            {animateIn && s.state !== "pending" && i < steps.length - 1 && i !== firstPending - 1 && (
              <m.span className="jline" initial={{ scaleX: 0 }} animate={{ scaleX: 1 }} transition={{ duration: 0.28, delay: 0.05 + i * 0.12, ease: [0.2, 0, 0, 1] }} />
            )}
            <m.span
              className="node"
              initial={animateIn ? { scale: 0.6, opacity: 0 } : false}
              animate={{ scale: 1, opacity: 1 }}
              transition={{ type: "spring", duration: 0.35, bounce: 0, delay: i * 0.12 + (s.state === "terminal" ? 0.08 : 0) }}
            >
              <Mark status={s.state === "pending" ? "pending" : s.status} label={s.state === "pending" ? t("Not reached") : s.label} />
            </m.span>
            <div className="k">{s.label}</div>
            {s.meta && <div className="t">{s.meta}</div>}
          </li>
        );
      })}
    </ol>
  );
}
