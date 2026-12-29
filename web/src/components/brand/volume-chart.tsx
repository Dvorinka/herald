import { useMemo, useState } from "react";

import type { Schemas } from "@/api/client";
import { Button } from "@/components/ui/button";
import { formatHour, formatNumber } from "@/lib/format";
import { intlLocale, t, useLocale } from "@/lib/i18n";

import { Swatch } from "./devices";
import { Terrain } from "./terrain";

type Bucket = Schemas["Stats"]["buckets"][number];

/** 908 -> 1000, 27 -> 30: a round top for the axis. */
export function niceMax(v: number): number {
  if (v <= 0) return 10;
  const p = 10 ** Math.floor(Math.log10(v));
  const n = v / p;
  const step = n <= 1 ? 1 : n <= 1.5 ? 1.5 : n <= 2 ? 2 : n <= 3 ? 3 : n <= 5 ? 5 : 10;
  return step * p;
}

const stopped = (b: Bucket) => b.failed + b.suppressed;

/** The exceptions of each bucket as terrain layers, on one shared scale. */
export function exceptionLayers(buckets: Bucket[], rows: number) {
  return {
    rows,
    max: Math.max(rows / 2, ...buckets.map((b) => b.bounced + b.complained + stopped(b))),
    layers: [
      { tincture: "gules" as const, values: buckets.map((b) => b.bounced) },
      { tincture: "purpure" as const, values: buckets.map((b) => b.complained) },
      { tincture: "sable" as const, values: buckets.map(stopped) },
    ],
  };
}

export const bucketLabel = (b: Bucket, hourly: boolean): string =>
  hourly ? formatHour(b.start) : new Date(b.start).toLocaleDateString(intlLocale(), { weekday: "short", day: "numeric" });

export const peakIndex = (buckets: Bucket[]): number => buckets.reduce((best, b, i) => (b.sent > (buckets[best]?.sent ?? -1) ? i : best), 0);

export function VolumeChart({ buckets, hourly, received }: { buckets: Bucket[]; hourly: boolean; received?: number }) {
  useLocale();
  const [hover, setHover] = useState<number | null>(null);
  const [asTable, setAsTable] = useState(false);
  const n = buckets.length;
  const label = (b: Bucket) => bucketLabel(b, hourly);
  const vMax = niceMax(Math.max(0, ...buckets.map((b) => b.sent)));
  const values = useMemo(() => buckets.map((b) => b.sent), [buckets]);
  const below = useMemo(() => exceptionLayers(buckets, 12), [buckets]);
  const peakI = peakIndex(buckets);
  const peak = buckets[peakI];
  const every = hourly ? 3 : n > 10 ? 5 : 1;
  const shown = hover === null ? undefined : buckets[hover];
  const sum = (f: (b: Bucket) => number) => buckets.reduce((a, b) => a + f(b), 0);
  const read = (f: (b: Bucket) => number) => formatNumber(shown ? f(shown) : sum(f));

  return (
    <section className="section card" aria-labelledby="vol-title" data-testid="volume">
      <div className="card-head">
        <h2 id="vol-title">{hourly ? t("Sent per hour") : t("Sent per day")}</h2>
        <span className="meta">{shown ? label(shown) : peak && peak.sent > 0 ? (hourly ? t("Peak {count} at {when}", { count: formatNumber(peak.sent), when: label(peak) }) : t("Peak {count} on {when}", { count: formatNumber(peak.sent), when: label(peak) })) : t("No emails sent")}</span>
        <div className="actions">
          <Button variant="ghost" size="sm" onClick={() => setAsTable((v) => !v)} aria-pressed={asTable}>
            {asTable ? t("Show as chart") : t("Show as table")}
          </Button>
        </div>
      </div>

      {asTable ? (
        <div className="overflow-x-auto">
          <table className="table table-plain table-compact">
            <thead>
              <tr>
                <th scope="col">{hourly ? t("Hour") : t("Day")}</th>
                <th scope="col" className="num">{t("Sent")}</th>
                <th scope="col" className="num">{t("Delivered")}</th>
                <th scope="col" className="num">{t("Bounced")}</th>
                <th scope="col" className="num">{t("Complained")}</th>
                <th scope="col" className="num">{t("Failed or suppressed")}</th>
              </tr>
            </thead>
            <tbody>
              {buckets.map((b) => (
                <tr key={b.start}>
                  <td>{label(b)}</td>
                  <td className="num">{formatNumber(b.sent)}</td>
                  <td className="num">{formatNumber(b.delivered)}</td>
                  <td className="num">{formatNumber(b.bounced)}</td>
                  <td className="num">{formatNumber(b.complained)}</td>
                  <td className="num">{formatNumber(stopped(b))}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <>
          <div className="readout" data-testid="analytics-totals">
            <span><small>{t("Sent")}</small><b>{read((b) => b.sent)}</b></span>
            <span><small>{t("Delivered")}</small><b>{read((b) => b.delivered)}</b></span>
            <span><small><Swatch tincture="gules" />{t("Bounced")}</small><b>{read((b) => b.bounced)}</b></span>
            <span><small><Swatch tincture="purpure" />{t("Complained")}</small><b>{read((b) => b.complained)}</b></span>
            <span><small><Swatch tincture="sable" />{t("Failed or suppressed")}</small><b>{read(stopped)}</b></span>
            {received !== undefined && <span className="readout-in"><small>{t("Received")}</small><b>{formatNumber(received)}</b></span>}
          </div>
          <div className="land t-azure" role="img" aria-label={peak ? t("Emails sent per {unit}, peak {peak} at {when}", { unit: hourly ? t("hour") : t("day"), peak: formatNumber(peak.sent), when: label(peak) }) : t("No emails sent")}>
            <span className="land-max" aria-hidden="true">{formatNumber(vMax)}</span>
            <Terrain values={values} max={vMax} below={below} active={hover} onActive={setHover} />
          </div>
          <div className="land-x" aria-hidden="true">
            {buckets.map((b, i) => (
              <span key={b.start} data-at={hover === i || undefined} className={i % (every * 2) === 0 ? undefined : "max-sm:invisible"}>{i % every === 0 ? label(b) : ""}</span>
            ))}
          </div>
        </>
      )}
    </section>
  );
}
