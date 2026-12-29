import { useState } from "react";

import { t, tn, useLocale } from "@/lib/i18n";

import { Mark } from "./marks";

export interface MapNode {
  id: string;
  name: string;
  note: string;
  status: string;
}
export interface MapLink {
  from: string;
  to: string;
  /** A fallback only carries mail when the first choice cools down. */
  fallback?: boolean;
}

const ROW = 58;
const MAX = 7;

/** Who sends through what: sources on the left, targets on the right, mail running along the lines between them. */
export function DispatchMap({
  from,
  to,
  links,
  busy,
  fromLabel,
  toLabel,
  ariaLabel,
}: {
  from: MapNode[];
  to: MapNode[];
  links: MapLink[];
  busy: string | null;
  fromLabel?: string;
  toLabel?: string;
  ariaLabel?: string;
}) {
  useLocale();
  const [hot, setHot] = useState<string | null>(null);
  const left = from.slice(0, MAX);
  const more = from.length - left.length;
  const rows = Math.max(left.length, to.length);
  const h = rows * ROW;
  // The shorter side sits in the middle of the taller one.
  const y = (i: number, n: number) => (rows - n) * (ROW / 2) + i * ROW + ROW / 2;
  const related = (id: string) => hot === null || hot === id || links.some((l) => (l.from === hot && l.to === id) || (l.to === hot && l.from === id));
  const column = (nodes: MapNode[], side: string) => (
    <ul className={`map-col map-${side}`} style={{ height: h }}>
      {nodes.map((n) => (
        <li key={n.id} data-dim={!related(n.id) || undefined} onPointerEnter={() => setHot(n.id)}>
          <Mark status={n.status} label="" />
          <span className="two"><span>{n.name}</span><span className="s">{n.note}</span></span>
        </li>
      ))}
    </ul>
  );
  return (
    <section className="map" aria-label={ariaLabel ?? t("Which domain sends through which provider")} onPointerLeave={() => setHot(null)}>
      <div className="map-heads"><b>{fromLabel ?? t("Domains")}</b><b>{toLabel ?? t("Providers")}</b></div>
      <div className="map-body">
        {column(left, "from")}
        <svg viewBox={`0 0 100 ${h}`} preserveAspectRatio="none" style={{ height: h }} aria-hidden="true">
          {links.map((l) => {
            const a = left.findIndex((n) => n.id === l.from), b = to.findIndex((n) => n.id === l.to);
            if (a < 0 || b < 0) return null;
            const y1 = y(a, left.length), y2 = y(b, to.length);
            const on = busy === l.to || (hot !== null && (hot === l.from || hot === l.to));
            const d = `M0 ${y1}C45 ${y1} 55 ${y2} 100 ${y2}`;
            return <g key={`${l.from}-${l.to}`} data-hot={on || undefined} data-dim={(hot !== null && !on) || undefined} data-fallback={l.fallback || undefined}><path d={d} className="map-wire" /><path d={d} className="map-mail" /></g>;
          })}
        </svg>
        {column(to, "to")}
      </div>
      {more > 0 && <p className="map-more">{tn(more, "and {count} more domain")}</p>}
    </section>
  );
}
