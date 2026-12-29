import { animate, m, useReducedMotion } from "motion/react";
import { useEffect, useState, type CSSProperties, type ReactNode } from "react";

import { formatNumber } from "@/lib/format";
import { t, useLocale } from "@/lib/i18n";
import type { Tincture } from "@/lib/status";

import { Mark } from "./marks";

/** Dot gauge: an arc of cells, three deep. The threshold is the ink pole; `higherIsBetter` flips which side is healthy. */
export function Gauge({ value, max, threshold, label, children, higherIsBetter = false }: { value: number; max: number; threshold: number; label: string; children: ReactNode; higherIsBetter?: boolean }) {
  const n = 40;
  const target = Math.max(0, Math.min(n, Math.floor((value / max) * (n - 1) + 1e-9) + 1));
  const reduce = useReducedMotion();
  const [swept, setSwept] = useState(0);
  useEffect(() => {
    if (reduce) return;
    const a = animate(0, target, { duration: 0.2 + (target * 14) / 1000, ease: [0.2, 0, 0, 1], onUpdate: (v) => setSwept(Math.round(v)) });
    return () => a.stop();
  }, [target, reduce]);
  const shown = reduce ? target : swept;
  const cx = 130, cy = 124;
  const rings = [88, 98, 108];
  const over = value > threshold;
  const near = !over && !higherIsBetter && value > threshold * 0.75;
  const tone = near ? "or" : over === higherIsBetter ? "vert" : higherIsBetter ? "or" : "gules";
  const ta = Math.PI * (1 - Math.min(1, threshold / max));
  const at = Math.min(1, threshold / max);
  return (
    <div className={`gauge t-${tone}`} role="img" aria-label={label}>
      <svg viewBox="0 0 260 134" aria-hidden="true">
        {Array.from({ length: n }, (_, k) => {
          const a = Math.PI * (1 - k / (n - 1));
          const past = k / (n - 1) > at;
          return rings.map((r, ring) => (
            <circle
              key={`${k}-${r}`} cx={(cx + r * Math.cos(a)).toFixed(2)} cy={(cy - r * Math.sin(a)).toFixed(2)} r={2.5 + ring * 0.35}
              className={k < shown ? "on" : past !== higherIsBetter ? "far" : "off"}
            />
          ));
        })}
        <line x1={cx + Math.cos(ta) * 78} y1={cy - Math.sin(ta) * 78} x2={cx + Math.cos(ta) * 120} y2={cy - Math.sin(ta) * 120} stroke="var(--fg)" strokeWidth="2.5" strokeLinecap="round" />
      </svg>
      <div className="read">{children}</div>
    </div>
  );
}

/** Used against a cap: a row of cells that fills up, amber near the end. `plain` compares sizes instead, where full is no warning; `level` warns when little is left, like a battery. */
export function CapCells({ used, cap, n = 36, plain = false, level = false }: { used: number; cap: number; n?: number; plain?: boolean; level?: boolean }) {
  const share = cap > 0 ? Math.min(1, used / cap) : 0;
  const on = share > 0 ? Math.max(1, Math.round(share * n)) : 0;
  return (
    <span className={`capcells t-${plain ? "purpure" : (level ? share <= 0.2 : share >= 0.8) ? "or" : "vert"}`} aria-hidden="true">
      {Array.from({ length: n }, (_, i) => <i key={i} data-on={i < on || undefined} />)}
    </span>
  );
}

/** Seal: a ring of cells, one arc per required item. Done arcs are lit, missing ones are hollow. */
export function Seal({ of, done, tincture = "vert", size = 200, label, children }: { of: number; done: number; tincture?: Tincture; size?: number; label?: string; children?: ReactNode }) {
  useLocale();
  const c = 110;
  const rings = [78, 90, 102];
  const items = Math.max(1, of);
  const each = Math.max(2, Math.round(44 / items));
  // One empty slot closes each arc, so items stay countable.
  const slots = items * (each + (items > 1 ? 1 : 0));
  return (
    <div className={`seal t-${tincture}${size <= 132 ? " seal-sm" : ""}`} style={{ width: size }} role="img" aria-label={label ?? t("{done} of {of} required records found", { done: formatNumber(done), of: formatNumber(of) })} data-testid="seal">
      <svg viewBox="0 0 220 220" aria-hidden="true">
        {Array.from({ length: items }, (_item, k) => (
          <m.g key={k} initial={{ opacity: 0 }} animate={{ opacity: 1 }} transition={{ duration: 0.24, delay: k * 0.05 }} className={k < done ? "on" : "off"}>
            {Array.from({ length: each }, (_, j) => {
              const a = ((k * (slots / items) + j + 0.5) / slots) * 2 * Math.PI - Math.PI / 2;
              return rings.map((r, ring) => <circle key={`${j}-${r}`} cx={(c + r * Math.cos(a)).toFixed(2)} cy={(c + r * Math.sin(a)).toFixed(2)} r={3 + ring * 0.6} />);
            })}
          </m.g>
        ))}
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

/** Attempts used out of a small allowance, one cell each. */
export function Pips({ used, max, tincture }: { used: number; max: number; tincture: Tincture }) {
  const label = `${formatNumber(used)} / ${formatNumber(max)}`;
  if (max > 10) return label;
  return <span className={`pips t-${tincture}`} role="img" aria-label={label} title={label}>{Array.from({ length: max }, (_, i) => <i key={i} data-on={i < used || undefined} />)}</span>;
}

/** Direct-delivery warm-up staircase: 14 steps from initial cap up to max cap, with today's step lit. */
export function WarmupRamp({ initial, max, todayCap, todayUsed }: { initial: number; max: number; todayCap: number; todayUsed: number }) {
  const steps = 14;
  const rows = 6;
  const safeMax = Math.max(1, max);
  const progress = safeMax > initial ? Math.max(0, Math.min(1, (todayCap - initial) / (safeMax - initial))) : 1;
  const todayStep = Math.round(progress * (steps - 1));
  const usedShare = todayCap > 0 ? Math.min(1, todayUsed / todayCap) : 0;
  const warn = usedShare >= 0.8;
  return (
    <div className={`warmup-ramp t-${warn ? "or" : "vert"}`} aria-hidden="true">
      {Array.from({ length: steps }, (_col, i) => {
        const capAt = initial + (safeMax - initial) * (i / (steps - 1));
        const height = Math.max(1, Math.round((capAt / safeMax) * rows));
        const state = i < todayStep ? "past" : i === todayStep ? "today" : "next";
        return (
          <span key={i} className="warmup-col" data-state={state}>
            {Array.from({ length: rows }, (_row, r) => {
              const fromBottom = rows - 1 - r;
              const on = fromBottom < height;
              const fill = state === "today" && on && fromBottom < Math.max(todayUsed > 0 ? 1 : 0, Math.round(usedShare * height));
              return <i key={r} data-on={on || undefined} data-fill={fill || undefined} />;
            })}
          </span>
        );
      })}
    </div>
  );
}
