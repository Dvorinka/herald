import { useState, type KeyboardEvent, type PointerEvent } from "react";
import { useNavigate } from "react-router";

import { formatNumber } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { statusOf } from "@/lib/status";

import { Mark } from "./marks";

export interface RecentItem {
  id: string;
  status: string;
  title: string;
  /** The word for this status here, when the shared one does not fit. */
  word?: string;
  to?: string;
}

const MAX = 60;

/**
 * The latest items as one line of cells, newest on the right, and a tally of
 * how they ended. Free slots stay visible, so a quiet project looks quiet.
 * Pointer or arrow keys pick an item, click or Enter opens it; the list below
 * holds the same items as links.
 */
export function Recent({ items, label }: { items: RecentItem[]; label: string }) {
  useLocale();
  const navigate = useNavigate();
  const [at, setAt] = useState<number | null>(null);
  const shown = items.slice(0, MAX);
  if (shown.length === 0) return null;
  const slots = shown.length <= 20 ? 30 : MAX;
  const tally = new Map<string, number>();
  for (const it of shown) tally.set(it.status, (tally.get(it.status) ?? 0) + 1);
  const word = (k: string) => shown.find((it) => it.status === k)?.word ?? (statusOf(k).label || k);
  const counts = [...tally].toSorted((a, b) => b[1] - a[1]);
  const summary = counts.map(([k, n]) => `${formatNumber(n)} ${word(k)}`).join(", ");
  // Index 0 is the newest item, drawn last.
  const active = at === null ? undefined : shown[at];
  const point = (e: PointerEvent<HTMLButtonElement>) => {
    const i = e.target instanceof HTMLElement ? e.target.dataset["i"] : undefined;
    if (i !== undefined) setAt(Number(i));
  };
  const onKey = (e: KeyboardEvent) => {
    const d = e.key === "ArrowLeft" ? 1 : e.key === "ArrowRight" ? -1 : 0;
    if (!d) return;
    e.preventDefault();
    setAt(Math.max(0, Math.min(shown.length - 1, at === null ? 0 : at + d)));
  };
  return (
    <section className="recent" aria-label={label}>
      <div className="recent-top">
        <b>{active ? active.title : tn(items.length, "{count} most recent")}</b>
        <ul>
          {counts.map(([k, n]) => <li key={k}><Mark status={k} label="" />{word(k)} <b>{formatNumber(n)}</b></li>)}
        </ul>
      </div>
      <button type="button" className="recent-cells" data-slots={slots} aria-label={t("Newest on the right: {summary}", { summary })} onPointerMove={point} onPointerLeave={() => setAt(null)} onBlur={() => setAt(null)} onKeyDown={onKey} onClick={() => active?.to && void navigate(active.to)}>
        {Array.from({ length: slots - shown.length }, (_, i) => <i key={i} />)}
        {shown.map((it, i) => <i key={it.id} data-i={i} data-at={i === at || undefined} className={`t-${statusOf(it.status).tincture}`} />).toReversed()}
      </button>
    </section>
  );
}
