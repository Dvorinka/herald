import { motion, useInView, useReducedMotion } from "motion/react";
import { useEffect, useRef, useState, useSyncExternalStore, type CSSProperties, type KeyboardEvent, type ReactNode, type Ref } from "react";

import { CopyButton } from "@/components/brand/copy-button";
import { Glyph, Mark } from "@/components/brand/marks";
import type { Tincture } from "@/lib/status";

import { RETRIES } from "./content";

type Action = { children: ReactNode; onInk?: boolean } & ({ href: string; onClick?: never } | { href?: never; onClick: () => void; busy?: boolean });

/** Primary action: the glyph sounds its call (three arcs ring out) on hover and focus. */
export function CallButton(props: Action) {
  const cls = `btn btn-call${props.onInk ? " on-ink-btn" : ""}`;
  const inner = (
    <>
      <span className="btn-glyph" aria-hidden="true">
        <Glyph />
        <svg className="arcs" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round">
          <path d="M5 8a6 6 0 0 1 0 8" />
          <path d="M10 5a10 10 0 0 1 0 14" />
          <path d="M15 2a14 14 0 0 1 0 20" />
        </svg>
      </span>
      <span>{props.children}</span>
    </>
  );
  if (props.href !== undefined) {
    return (
      <a className={cls} href={props.href}>
        {inner}
      </a>
    );
  }
  // aria-disabled, not disabled: focus stays on the button while it is working.
  return (
    <button type="button" className={cls} aria-disabled={props.busy ? true : undefined} onClick={() => !props.busy && props.onClick()}>
      {inner}
    </button>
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

/** A section's plate number, flown as a swallowtail pennant. */
export function Folio({ n, children }: { n: string; children: ReactNode }) {
  return (
    <p className="folio">
      <b>{n}</b>
      <span>{children}</span>
    </p>
  );
}

/** Arrow keys, Home and End move between tabs and focus follows, as a tablist should. */
export function tabKeys<T extends string>(prefix: string, ids: readonly T[], cur: T, set: (id: T) => void, vertical = false) {
  return (e: KeyboardEvent<HTMLElement>) => {
    let i = ids.indexOf(cur);
    if (e.key === (vertical ? "ArrowDown" : "ArrowRight")) i = (i + 1) % ids.length;
    else if (e.key === (vertical ? "ArrowUp" : "ArrowLeft")) i = (i - 1 + ids.length) % ids.length;
    else if (e.key === "Home") i = 0;
    else if (e.key === "End") i = ids.length - 1;
    else return;
    const id = ids[i];
    if (!id) return;
    e.preventDefault();
    set(id);
    requestAnimationFrame(() => document.getElementById(`${prefix}-${id}`)?.focus());
  };
}

/** A code sample with a copy button; the text is copied exactly as shown. */
export function Code({ label, children }: { label: string; children: string }) {
  return (
    <div className="snip">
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

const ARMS: { tincture: Tincture; word: string; status?: string; says: string }[] = [
  { tincture: "vert", word: "Delivered", status: "delivered", says: "vert, diagonal hatch" },
  { tincture: "azure", word: "Sent", status: "sent", says: "azure, horizontal hatch" },
  { tincture: "or", word: "Delayed", status: "delayed", says: "or, dotted" },
  { tincture: "gules", word: "Bounced", status: "bounced", says: "gules, vertical hatch" },
  { tincture: "purpure", word: "Complained", status: "complained", says: "purpure, the other diagonal" },
  { tincture: "sable", word: "The brand", says: "sable, crosshatch" },
];

/**
 * A shield per status, hatched the way heralds printed colour in plain ink,
 * and a switch that takes the colour out of the whole page to prove it. Where
 * the browser has view transitions, the change prints down the screen like a
 * pass of the print head.
 */
export function Tinctures() {
  const [mono, setMono] = useState(false);
  const reduce = useReducedMotion();
  useEffect(() => () => document.documentElement.removeAttribute("data-ink-only"), []);
  const flip = () => {
    const next = !mono;
    // The attribute is the change the view transition captures; the button's own state may follow.
    const apply = () => {
      document.documentElement.toggleAttribute("data-ink-only", next);
      setMono(next);
    };
    if (reduce || !document.startViewTransition) apply();
    else document.startViewTransition(apply);
  };
  return (
    <div className="tinctures">
      <ul className="arms-grid">
        {ARMS.map((a) => (
          <li key={a.tincture} className={`arm t-${a.tincture}`}>
            <span className="shield" aria-hidden="true">
              <i className="shield-fill tinct" />
              <svg className="shield-line" viewBox="0 0 24 30">
                <path d="M1.5 1.5H22.5V13C22.5 21 17 26 12 28.5C7 26 1.5 21 1.5 13Z" />
              </svg>
              <span className="shield-charge">{a.status ? <Mark status={a.status} label="" /> : <Glyph />}</span>
            </span>
            <span className="w">{a.word}</span>
            <span className="h">{a.says}</span>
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
        <button type="button" className="mono-switch" aria-pressed={mono} onClick={flip}>
          <span className="knob" aria-hidden="true" />
          Print the whole page in black and white
        </button>
        <p className="mono-note" aria-live="polite">
          {mono ? "The page is ink only now. Scroll anywhere: every status still reads by its hatch and its shape." : ""}
        </p>
      </div>
    </div>
  );
}

/** The repeating border of all seven tinctures, the way a bordure frames a shield. */
export function Bordure({ className = "bordure-l", count = 28 }: { className?: string; count?: number }) {
  const order: Tincture[] = ["sable", "vert", "azure", "or", "gules", "purpure", "argent"];
  return (
    <div className={className} aria-hidden="true" style={{ gridTemplateColumns: `repeat(${count}, minmax(0, 1fr))` }}>
      {Array.from({ length: count }, (_, i) => (
        <i key={i} className={`tinct t-${order[i % order.length] ?? "sable"}`} />
      ))}
    </div>
  );
}

/** herald's own arms: the trumpet on a crosshatched field, with the rule it lives by on the scroll. */
export function Arms({ glyph }: { glyph: Ref<SVGSVGElement> }) {
  return (
    <figure className="arms" role="img" aria-label="herald's arms: the trumpet on a black field, with the motto: stored before acknowledged">
      <svg viewBox="0 0 260 330" aria-hidden="true">
        <defs>
          <pattern id="arms-hatch" width="6" height="6" patternUnits="userSpaceOnUse">
            <path d="M0 .5H6M.5 0V6" stroke="currentColor" strokeWidth=".7" opacity=".28" />
          </pattern>
        </defs>
        <path className="arms-shield" d="M28 8H232V114C232 180 184 222 130 247C76 222 28 180 28 114Z" />
        <path className="arms-field" d="M28 8H232V114C232 180 184 222 130 247C76 222 28 180 28 114Z" fill="url(#arms-hatch)" />
        <path className="arms-inner" d="M42 22H218V112C218 170 177 207 130 230C83 207 42 170 42 112Z" />
        <path className="arms-ribbon" d="M10 262H250L236 288L250 314H10L24 288Z" />
        <text x="130" y="293" textAnchor="middle">
          Stored before acknowledged
        </text>
      </svg>
      <Glyph ref={glyph} className="arms-glyph" />
    </figure>
  );
}

const noop = () => () => {};

/** When each line starts typing and how long it takes, one keystroke per character. */
function typing(lines: readonly string[]) {
  const timing: CSSProperties[] = [];
  let at = 0.2;
  for (const l of lines) {
    const keys = l.length + 2; // the "$ " prompt is part of the line
    timing.push({ animationDelay: `${at}s`, animationDuration: `${keys * 16}ms`, animationTimingFunction: `steps(${keys}, end)` });
    at += keys * 0.016 + 0.32;
  }
  return { timing, end: at };
}

/**
 * The quickstart as a terminal; Copy takes the commands without prompts. With
 * script and motion, it types itself out the first time it comes into view;
 * without either, every line is simply there.
 */
export function Terminal({ lines, out }: { lines: readonly string[]; out: string }) {
  const ref = useRef<HTMLDivElement>(null);
  const seen = useInView(ref, { once: true, margin: "0px 0px -25% 0px" });
  const reduce = useReducedMotion();
  // False in the prerendered HTML and while hydrating, so the page without
  // script shows every line; true once the browser has taken over.
  const live = useSyncExternalStore(noop, () => true, () => false);
  const armed = live && !reduce;
  const { timing, end } = typing(lines);
  return (
    <div ref={ref} className={`term${armed ? " armed" : ""}${armed && seen ? " play" : ""}`}>
      <div className="code-bar">
        <span>Terminal</span>
        <CopyButton value={lines.join("\n")} label="Copy the commands" />
      </div>
      <pre>
        {lines.map((l, i) => (
          <span key={l} className="cmd" style={timing[i]}>
            <span className="ps" aria-hidden="true">
              ${" "}
            </span>
            {l}
          </span>
        ))}
        <span className="out" style={{ animationDelay: `${end}s` }}>
          {out}
        </span>
        <span className="prompt" aria-hidden="true" style={{ animationDelay: `${end + 0.3}s` }}>
          <span className="ps">$ </span>
          <i className="caret" />
        </span>
      </pre>
    </div>
  );
}
