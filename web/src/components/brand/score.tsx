import type { KeyboardEvent, PointerEvent } from "react";

import { formatRelative } from "@/lib/format";
import { t, tText, useLocale } from "@/lib/i18n";
import { statusOf } from "@/lib/status";

import { Mark } from "./marks";

export interface Note {
  id: string;
  lane: string;
  status: string;
  title: string;
  at: string;
}

const BEATS = 48;
/** A phone has room for half of them (objects.css hides the rest). */
const BEATS_SM = 24;

/**
 * Events written like music: a line per source, a note per event, newest on
 * the right. Pointer or arrow keys play a note, click or Enter opens it; the
 * table below holds the same events with their links.
 */
export function Score({ notes, lanes, at, onAt, onOpen }: { notes: Note[]; lanes: { key: string; label: string }[]; at: number; onAt: (i: number) => void; onOpen: (i: number) => void }) {
  useLocale();
  const shown = notes.slice(0, BEATS);
  const active = shown[at] ?? shown[0];
  if (!active) return null;
  const used = lanes.filter((l) => shown.some((n) => n.lane === l.key));
  const pick = (e: PointerEvent<HTMLButtonElement>) => {
    const box = e.currentTarget.getBoundingClientRect();
    const beats = window.matchMedia("(max-width: 640px)").matches ? BEATS_SM : BEATS;
    const i = beats - 1 - Math.floor(((e.clientX - box.left) / box.width) * beats);
    if (i >= 0 && i < shown.length && i !== at) onAt(i);
  };
  const onKey = (e: KeyboardEvent) => {
    const d = e.key === "ArrowLeft" ? 1 : e.key === "ArrowRight" ? -1 : 0;
    if (!d) return;
    e.preventDefault();
    onAt(Math.max(0, Math.min(shown.length - 1, at + d)));
  };
  return (
    <section className="score" aria-label={t("Latest events by source")}>
      <div className="score-read">
        <Mark status={active.status} label="" />
        <b>{active.title}</b>
        <span>{formatRelative(active.at)}</span>
      </div>
      <div className="score-staff" style={{ gridTemplateRows: `repeat(${used.length}, 30px)` }}>
        <div className="score-lanes">{used.map((l) => <span key={l.key} data-on={active.lane === l.key || undefined}>{tText(l.label)}</span>)}</div>
        <button type="button" className="score-notes" onPointerMove={pick} onClick={() => onOpen(at)} onKeyDown={onKey} aria-label={t("Pick an event with the arrow keys, Enter inspects it. Now: {title}", { title: active.title })}>
          {used.map((l, y) => <i key={l.key} className="score-line" style={{ gridRow: y + 1 }} />)}
          {shown.map((n, i) => (
            <i key={n.id} className={`beat t-${statusOf(n.status).tincture}`} data-at={n === active || undefined} data-early={i >= BEATS_SM || undefined} style={{ gridColumn: -(i + 2), gridRow: used.findIndex((l) => l.key === n.lane) + 1 }} />
          ))}
        </button>
      </div>
    </section>
  );
}
