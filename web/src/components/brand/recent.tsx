import { Link } from "react-router";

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
 */
export function Recent({ items, label }: { items: RecentItem[]; label: string }) {
  useLocale();
  const shown = items.slice(0, MAX);
  if (shown.length === 0) return null;
  const slots = shown.length <= 20 ? 30 : MAX;
  const tally = new Map<string, number>();
  for (const it of shown) tally.set(it.status, (tally.get(it.status) ?? 0) + 1);
  const word = (k: string) => shown.find((it) => it.status === k)?.word ?? (statusOf(k).label || k);
  const counts = [...tally].toSorted((a, b) => b[1] - a[1]);
  const summary = counts.map(([k, n]) => `${formatNumber(n)} ${word(k)}`).join(", ");
  return (
    <section className="recent" aria-label={label}>
      <div className="recent-top">
        <b>{tn(items.length, "{count} most recent")}</b>
        <ul>
          {counts.map(([k, n]) => <li key={k}><Mark status={k} label="" />{word(k)} <b>{formatNumber(n)}</b></li>)}
        </ul>
      </div>
      <div className="recent-cells" data-slots={slots} role="group" aria-label={t("Newest on the right: {summary}", { summary })}>
        {Array.from({ length: slots - shown.length }, (_, i) => <i key={i} />)}
        {shown.toReversed().map((it) =>
          it.to ? <Link key={it.id} to={it.to} className={`t-${statusOf(it.status).tincture}`} title={it.title} aria-label={it.title} tabIndex={-1} /> : <i key={it.id} className={`t-${statusOf(it.status).tincture}`} title={it.title} />,
        )}
      </div>
    </section>
  );
}
