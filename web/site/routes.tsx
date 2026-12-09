import { useInView, useReducedMotion } from "motion/react";
import { useEffect, useRef, useState, type RefObject } from "react";

import { Glyph } from "@/components/brand/marks";

import { WAYS_IN, WAYS_OUT, type Route } from "./content";

interface Wire {
  id: string;
  side: "in" | "out";
  d: string;
}

/**
 * Wires from every chip to the core, measured from the layout so they follow
 * any width. The stacked (phone) layout sets --wires: 0 and draws none.
 */
function useWires(box: RefObject<HTMLDivElement | null>) {
  const [wires, setWires] = useState<{ w: number; h: number; list: Wire[] }>({ w: 0, h: 0, list: [] });
  useEffect(() => {
    const el = box.current;
    if (!el) return;
    const measure = () => {
      const core = el.querySelector<HTMLElement>(".sw-core");
      if (!core || getComputedStyle(el).getPropertyValue("--wires").trim() !== "1") {
        setWires({ w: 0, h: 0, list: [] });
        return;
      }
      const b = el.getBoundingClientRect();
      const c = core.getBoundingClientRect();
      const cy = c.top + c.height / 2 - b.top;
      const list: Wire[] = [];
      for (const chip of el.querySelectorAll<HTMLElement>("[data-wire]")) {
        const r = chip.getBoundingClientRect();
        const y = r.top + r.height / 2 - b.top;
        const side = chip.dataset["side"] === "out" ? "out" : "in";
        const [x1, y1, x2, y2] = side === "in" ? [r.right - b.left, y, c.left - b.left, cy] : [c.right - b.left, cy, r.left - b.left, y];
        const mx = (x1 + x2) / 2;
        list.push({ id: chip.dataset["wire"] ?? "", side, d: `M${x1} ${y1} C${mx} ${y1} ${mx} ${y2} ${x2} ${y2}` });
      }
      setWires({ w: b.width, h: b.height, list });
    };
    measure();
    void document.fonts?.ready.then(measure);
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, [box]);
  return wires;
}

const ORDER = ["v0.1", "v0.2", "v0.4", "v0.5"] as const;
const later = (a: Route, b: Route) => ORDER[Math.max(ORDER.indexOf(a.since), ORDER.indexOf(b.since))] ?? "v0.1";

function Ways({ side, legend, routes, cur, onPick }: { side: "in" | "out"; legend: string; routes: Route[]; cur: string; onPick: (id: string) => void }) {
  return (
    <fieldset className={`sw-ways sw-${side}`}>
      <legend>{legend}</legend>
      {routes.map((r) => (
        <label key={r.id} className="sw-chip" data-wire={r.id} data-side={side}>
          <input type="radio" name={`way-${side}`} value={r.id} checked={cur === r.id} onChange={() => onPick(r.id)} />
          <span className="sw-label">{r.label}</span>
          <span className="sw-since">{r.since}</span>
          <span className="sw-note">{r.note}</span>
        </label>
      ))}
    </fieldset>
  );
}

/**
 * The switchboard: pick a way in and a way out, and the wires, the events and
 * the sentence underneath follow. Until someone picks, it walks through the
 * pairs on its own while it is on screen.
 */
export function Routes() {
  const box = useRef<HTMLDivElement>(null);
  const [inId, setIn] = useState(WAYS_IN[0]?.id ?? "");
  const [outId, setOut] = useState(WAYS_OUT[0]?.id ?? "");
  const [touched, setTouched] = useState(false);
  const seen = useInView(box, { margin: "-15% 0px -15% 0px" });
  const reduce = useReducedMotion();
  const wires = useWires(box);

  useEffect(() => {
    if (!seen || reduce || touched) return;
    let i = 0;
    const t = window.setInterval(() => {
      if (document.hidden) return;
      i += 1;
      setIn(WAYS_IN[i % WAYS_IN.length]?.id ?? "");
      setOut(WAYS_OUT[(i + Math.floor(i / WAYS_IN.length)) % WAYS_OUT.length]?.id ?? "");
    }, 3200);
    return () => window.clearInterval(t);
  }, [seen, reduce, touched]);

  // A pick ends the tour for good; the visitor is driving now.
  const pick = (set: (id: string) => void, id: string) => {
    setTouched(true);
    set(id);
  };

  const a = WAYS_IN.find((r) => r.id === inId) ?? WAYS_IN[0];
  const b = WAYS_OUT.find((r) => r.id === outId) ?? WAYS_OUT[0];
  if (!a || !b) return null;
  const when = later(a, b);

  return (
    <div className="sw-wrap">
      <div ref={box} className="sw">
        <svg className="sw-wires" width={wires.w} height={wires.h} viewBox={`0 0 ${wires.w || 1} ${wires.h || 1}`} aria-hidden="true">
          {wires.list.map((w) => {
            const on = w.side === "in" ? w.id === inId : w.id === outId;
            return <path key={`${w.side}-${w.id}`} d={w.d} className={on ? "on" : undefined} />;
          })}
          {wires.list
            .filter((w) => (w.side === "in" ? w.id === inId : w.id === outId))
            .map((w) => (
              <path key={`sig-${w.side}-${w.id}`} d={w.d} className={`sig sig-${w.side}`} pathLength={100} />
            ))}
        </svg>

        <Ways side="in" legend="Ways in" routes={WAYS_IN} cur={inId} onPick={(id) => pick(setIn, id)} />

        <div className="sw-core on-ink">
          <div className="sw-core-head">
            <Glyph className="sw-glyph" />
            <span>herald</span>
          </div>
          <ul className="sw-parts">
            <li>Stored before it is acknowledged</li>
            <li>Suppressions checked before handoff</li>
            <li>A Postgres outbox that retries</li>
            <li>One event log, signed webhooks</li>
          </ul>
          <div className="sw-events" aria-label="What your app hears for this route">
            <code>
              inbound.received
              <span>
                {'{"source": '}
                <b key={a.value}>&quot;{a.value}&quot;</b>
                {"}"}
              </span>
            </code>
            <code>
              email.delivered
              <span>
                {'{"provider": '}
                <b key={b.value}>&quot;{b.value}&quot;</b>
                {"}"}
              </span>
            </code>
          </div>
        </div>

        <Ways side="out" legend="Ways out" routes={WAYS_OUT} cur={outId} onPick={(id) => pick(setOut, id)} />
      </div>

      <p className="sw-say" aria-live={touched ? "polite" : "off"}>
        {a.says}, and {b.says}. <b>{when === "v0.1" ? "Both are part of v0.1." : `This pair arrives in ${when}.`}</b> Nothing else changes: the
        API, the events and the raw bytes are the same on every route.
      </p>
    </div>
  );
}
