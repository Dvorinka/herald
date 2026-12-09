import { motion, useInView, useReducedMotion } from "motion/react";
import { useRef, useState, type ReactNode } from "react";

import { CopyButton } from "@/components/brand/copy-button";
import { Glyph, Mark } from "@/components/brand/marks";
import type { Tincture } from "@/lib/status";

import { RETRIES } from "./content";

/** Primary action: the glyph sounds its call (three arcs ring out) on hover and focus. */
export function CallButton({ href, children, onInk = false }: { href: string; children: ReactNode; onInk?: boolean }) {
  return (
    <a className={`btn btn-call${onInk ? " on-ink-btn" : ""}`} href={href}>
      <span className="btn-glyph" aria-hidden="true">
        <Glyph />
        <svg className="arcs" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round">
          <path d="M5 8a6 6 0 0 1 0 8" />
          <path d="M10 5a10 10 0 0 1 0 14" />
          <path d="M15 2a14 14 0 0 1 0 20" />
        </svg>
      </span>
      <span>{children}</span>
    </a>
  );
}

/** Secondary action: ink floods the outline from the left on hover. */
export function LineButton({ href, children, onInk = false }: { href: string; children: ReactNode; onInk?: boolean }) {
  return (
    <a className={`btn btn-line${onInk ? " on-ink-btn" : ""}`} href={href}>
      <span>{children}</span>
    </a>
  );
}

/** A code sample with a copy button; the text is copied exactly as shown. */
export function Code({ label, children }: { label: string; children: string }) {
  return (
    <div className="code">
      <div className="code-bar">
        <span>{label}</span>
        <CopyButton value={children} label={`Copy ${label}`} />
      </div>
      <pre>
        <code>{children}</code>
      </pre>
    </div>
  );
}

/** Inbound, in the order that matters: nothing is acknowledged before it is stored. */
const RECEIPT: { status: string; k: string; t: string }[] = [
  { status: "received", k: "Raw bytes arrive", t: "POST /v1/inbound, message/rfc822" },
  { status: "delivered", k: "Written to Postgres", t: "verbatim, with its SHA-256" },
  { status: "delivered", k: "202 Accepted", t: "only now; anything earlier and the pusher retries" },
  { status: "routed", k: "Parsed and routed", t: "headers, recipient, project" },
  { status: "routed", k: "inbound.received", t: "signed webhook to your app" },
];

export function Receipt() {
  const ref = useRef<HTMLOListElement>(null);
  const seen = useInView(ref, { once: true, margin: "0px 0px -15% 0px" });
  const reduce = useReducedMotion();
  return (
    <ol ref={ref} className="receipt" aria-label="What happens when a message arrives">
      {RECEIPT.map((s, i) => (
        <motion.li
          key={s.k}
          className={i === 2 ? "ack" : undefined}
          initial={reduce ? false : { opacity: 0, x: -10 }}
          animate={seen || reduce ? { opacity: 1, x: 0 } : undefined}
          transition={{ type: "spring", duration: 0.4, bounce: 0, delay: i * 0.09 }}
        >
          <span className="node">
            <Mark status={s.status} label="" />
          </span>
          <span className="k">{s.k}</span>
          <span className="t">{s.t}</span>
        </motion.li>
      ))}
    </ol>
  );
}

/**
 * The retry ladder: a failed webhook is tried again on this schedule, about 28
 * hours in all. Rungs are evenly spaced; the label under each is the wait
 * before that attempt.
 */
export function Ladder() {
  const ref = useRef<HTMLDivElement>(null);
  const seen = useInView(ref, { once: true, margin: "0px 0px -15% 0px" });
  const reduce = useReducedMotion();
  const play = seen || reduce;
  const last = RETRIES.length - 1;
  return (
    <div ref={ref} className="ladder-l">
      <div className="rail" role="img" aria-label="Retries after a failed webhook: now, then after 5 seconds, 5 minutes, 30 minutes, 2 hours, 5 hours, 10 hours and 10 hours.">
        <motion.i className="rail-line" initial={reduce ? false : { scaleX: 0 }} animate={play ? { scaleX: 1 } : undefined} transition={{ duration: 1.1, ease: [0.2, 0, 0, 1] }} />
        {RETRIES.map((r, i) => (
          <motion.span
            key={i}
            className={i === last ? "rung last t-or" : "rung"}
            style={{ left: `${(i / last) * 100}%` }}
            initial={reduce ? false : { scale: 0.6, opacity: 0 }}
            animate={play ? { scale: 1, opacity: 1 } : undefined}
            transition={{ type: "spring", duration: 0.35, bounce: 0, delay: 0.1 + (i / last) * 0.9 }}
          >
            <i />
            <b>{i === 0 ? r.label : `+${r.label}`}</b>
          </motion.span>
        ))}
      </div>
      <p className="ladder-note">Eight attempts over about 28 hours. If the last one fails, the delivery is marked failed and stays in the log.</p>
    </div>
  );
}

const LEGEND: { tincture: Tincture; word: string; heraldry: string; hatch: string }[] = [
  { tincture: "vert", word: "Delivered", heraldry: "vert", hatch: "diagonal" },
  { tincture: "azure", word: "Sent", heraldry: "azure", hatch: "horizontal" },
  { tincture: "or", word: "Delayed", heraldry: "or", hatch: "dotted" },
  { tincture: "gules", word: "Bounced", heraldry: "gules", hatch: "vertical" },
  { tincture: "purpure", word: "Complained", heraldry: "purpure", hatch: "diagonal, the other way" },
  { tincture: "sable", word: "The brand", heraldry: "sable", hatch: "crosshatch" },
];

/** The tinctures with their hatches, and a switch that takes the colour away to prove the point. */
export function Tinctures() {
  const [mono, setMono] = useState(false);
  return (
    <div className={mono ? "tinctures ink-only" : "tinctures"}>
      <ul className="legend-l">
        {LEGEND.map((l) => (
          <li key={l.tincture}>
            <i className={`tinct t-${l.tincture}`} aria-hidden="true" />
            <span className="w">{l.word}</span>
            <span className="h">
              {l.heraldry}, {l.hatch}
            </span>
          </li>
        ))}
      </ul>
      <div className="meter-card">
        <div className="meter-head">
          <span>An example day</span>
          <span className="meter-note">9,500 messages</span>
        </div>
        <div className="meter meter-lg" role="img" aria-label="Example: 9,412 delivered, 61 delayed, 23 bounced, 4 complained">
          <i className="tinct t-argent" style={{ flex: "9412 1 0%" }} />
          <i className="tinct t-or" style={{ flex: "61 1 0%", minWidth: 14 }} />
          <i className="tinct t-gules" style={{ flex: "23 1 0%", minWidth: 14 }} />
          <i className="tinct t-purpure" style={{ flex: "4 1 0%", minWidth: 14 }} />
        </div>
        <div className="meter-legend">
          <span>
            <i className="swatch tinct t-argent" />
            Delivered <b>9,412</b>
          </span>
          <span>
            <i className="swatch tinct t-or" />
            Delayed <b>61</b>
          </span>
          <span>
            <i className="swatch tinct t-gules" />
            Bounced <b>23</b>
          </span>
          <span>
            <i className="swatch tinct t-purpure" />
            Complained <b>4</b>
          </span>
        </div>
        <button type="button" className="mono-switch" aria-pressed={mono} onClick={() => setMono((m) => !m)}>
          <span className="knob" aria-hidden="true" />
          Print it in black and white
        </button>
      </div>
    </div>
  );
}

/** The repeating border of all seven tinctures, the way a bordure frames a shield. */
export function Bordure() {
  const order: Tincture[] = ["sable", "vert", "azure", "or", "gules", "purpure", "argent"];
  return (
    <div className="bordure-l" aria-hidden="true">
      {Array.from({ length: 28 }, (_, i) => (
        <i key={i} className={`tinct t-${order[i % order.length] ?? "sable"}`} />
      ))}
    </div>
  );
}

/** The quickstart as a terminal; Copy takes the commands without prompts. */
export function Terminal({ lines, out }: { lines: readonly string[]; out: string }) {
  return (
    <div className="term on-ink">
      <div className="code-bar">
        <span>Terminal</span>
        <CopyButton value={lines.join("\n")} label="Copy the commands" />
      </div>
      <pre>
        {lines.map((l) => (
          <span key={l} className="cmd">
            <span className="ps" aria-hidden="true">
              ${" "}
            </span>
            {l}
            {"\n"}
          </span>
        ))}
        <span className="out">{out}</span>
      </pre>
    </div>
  );
}
