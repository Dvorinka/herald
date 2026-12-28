import { useState } from "react";

import type { Schemas } from "@/api/client";
import { Button } from "@/components/ui/button";
import { formatHour, formatNumber } from "@/lib/format";
import { intlLocale, t, useLocale } from "@/lib/i18n";

import { Swatch } from "./devices";

type Bucket = Schemas["Stats"]["buckets"][number];

/** 908 -> 1000, 27 -> 30: a round top for the axis. */
export function niceMax(v: number): number {
  if (v <= 0) return 10;
  const p = 10 ** Math.floor(Math.log10(v));
  const n = v / p;
  const step = n <= 1 ? 1 : n <= 1.5 ? 1.5 : n <= 2 ? 2 : n <= 3 ? 3 : n <= 5 ? 5 : 10;
  return step * p;
}

/** Catmull-Rom through the points, as cubic Beziers, clamped to the plot. */
export function smoothPath(pts: [number, number][], floor = 100): string {
  if (pts.length === 0) return "";
  const [first] = pts;
  let d = `M${first?.[0] ?? 0} ${first?.[1] ?? floor}`;
  for (let k = 0; k < pts.length - 1; k++) {
    const p0 = pts[k - 1] ?? pts[k], p1 = pts[k], p2 = pts[k + 1], p3 = pts[k + 2] ?? p2;
    if (!p0 || !p1 || !p2 || !p3) continue;
    const c1y = Math.min(floor, p1[1] + (p2[1] - p0[1]) / 6);
    const c2y = Math.min(floor, p2[1] - (p3[1] - p1[1]) / 6);
    d += ` C${(p1[0] + (p2[0] - p0[0]) / 6).toFixed(2)} ${c1y.toFixed(2)} ${(p2[0] - (p3[0] - p1[0]) / 6).toFixed(2)} ${c2y.toFixed(2)} ${p2[0].toFixed(2)} ${p2[1].toFixed(2)}`;
  }
  return d;
}

const stopped = (b: Bucket) => b.failed + b.suppressed;

export function VolumeChart({ buckets, hourly }: { buckets: Bucket[]; hourly: boolean }) {
  useLocale();
  const [hover, setHover] = useState<number | null>(null);
  const [asTable, setAsTable] = useState(false);
  const n = buckets.length;
  const label = (b: Bucket) =>
    hourly
      ? formatHour(b.start)
      : new Date(b.start).toLocaleDateString(intlLocale(), { weekday: "short", day: "numeric" });
  const vMax = niceMax(Math.max(...buckets.map((b) => b.sent)));
  const eMax = niceMax(Math.max(3, ...buckets.map((b) => b.bounced + b.complained + stopped(b))));
  const pts = buckets.map((b, i): [number, number] => [((i + 0.5) / n) * 240, 100 - (b.sent / vMax) * 100]);
  const line = smoothPath(pts);
  const peakI = buckets.reduce((best, b, i) => (b.sent > (buckets[best]?.sent ?? -1) ? i : best), 0);
  const peak = buckets[peakI];
  const every = hourly ? 3 : n > 10 ? 5 : 1;
  const hb = hover === null ? undefined : buckets[hover];

  return (
    <section className="section card" aria-labelledby="vol-title" data-testid="volume">
      <div className="card-head">
        <h2 id="vol-title">{hourly ? t("Sent per hour") : t("Sent per day")}</h2>
        <span className="meta hidden sm:inline">{hourly ? t("volume above, what went wrong below, same hours") : t("volume above, what went wrong below, same days")}</span>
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
        <div className="relative max-sm:mt-10" onMouseLeave={() => setHover(null)}>
          <div className="vol" style={{ height: 200 }}>
            <div className="y"><span>{formatNumber(vMax)}</span><span>{formatNumber(vMax / 2)}</span><span>0</span></div>
            <div className="plot" role="img" aria-label={peak ? t("Emails sent per {unit}, peak {peak} at {when}", { unit: hourly ? t("hour") : t("day"), peak: formatNumber(peak.sent), when: label(peak) }) : t("No emails sent")}>
              <div className="g"><i /><i /><i /></div>
              <svg className="area" viewBox="0 0 240 100" preserveAspectRatio="none" aria-hidden="true">
                <path className="fill" d={`${line} L${pts.at(-1)?.[0] ?? 240} 100 L${pts[0]?.[0] ?? 0} 100 Z`} />
                <path className="line" d={line} />
              </svg>
              {peak && peak.sent > 0 && (
                <div className={`peak ${peakI + 0.5 > n * 0.5 ? "left" : ""}`} style={{ left: `${((peakI + 0.5) / n) * 100}%`, top: `${100 - (peak.sent / vMax) * 100}%` }} data-testid="peak">
                  <span className="flag">{hourly ? t("Peak {count} at {when}", { count: formatNumber(peak.sent), when: label(peak) }) : t("Peak {count} on {when}", { count: formatNumber(peak.sent), when: label(peak) })}</span>
                  <span className="pole" />
                </div>
              )}
            </div>
          </div>
          <div className="plot-label">
            <span><b>{t("Exceptions")}</b></span>
            <span className="row-3"><Swatch tincture="gules" />{t("Bounced")}</span>
            <span className="row-3"><Swatch tincture="purpure" />{t("Complained")}</span>
            <span className="row-3"><Swatch tincture="sable" />{t("Failed or suppressed")}</span>
          </div>
          <div className="vol" style={{ height: 110 }}>
            <div className="y"><span>{eMax}</span><span>{eMax / 2}</span><span>0</span></div>
            <div className="plot" role="img" aria-label={hourly ? t("Exceptions per hour") : t("Exceptions per day")}>
              <div className="g"><i /><i /><i /></div>
              <div className="exc">
                {buckets.map((b) => (
                  <div className="col" key={b.start}>
                    {b.bounced > 0 && <i className="tinct t-gules" style={{ height: `${(b.bounced / eMax) * 100}%` }} />}
                    {b.complained > 0 && <i className="tinct t-purpure" style={{ height: `${(b.complained / eMax) * 100}%` }} />}
                    {stopped(b) > 0 && <i className="tinct t-sable" style={{ height: `${(stopped(b) / eMax) * 100}%` }} />}
                  </div>
                ))}
              </div>
            </div>
          </div>
          <div className="vol">
            <div />
            <div className="xlab">
              {buckets.map((b, i) => (
                <span key={b.start} className={i % (every * 2) === 0 ? undefined : "max-sm:invisible"}>{i % every === 0 ? label(b) : ""}</span>
              ))}
            </div>
          </div>
          <div className="hit" aria-hidden="true">
            {buckets.map((b, i) => (
              <i key={b.start} onMouseEnter={() => setHover(i)} />
            ))}
          </div>
          {hb && hover !== null && (
            <div className="tip on" style={{ left: `clamp(0px, calc(56px + ${((hover + 0.5) / n) * 100}% - 95px), calc(100% - 200px))`, top: 8 }}>
              <div className="h">{label(hb)}</div>
              <div className="r">{t("Sent")}<b>{formatNumber(hb.sent)}</b></div>
              <div className="r"><Swatch tincture="argent" />{t("Delivered")}<b>{formatNumber(hb.delivered)}</b></div>
              <div className="r"><Swatch tincture="gules" />{t("Bounced")}<b>{formatNumber(hb.bounced)}</b></div>
              <div className="r"><Swatch tincture="purpure" />{t("Complained")}<b>{formatNumber(hb.complained)}</b></div>
              <div className="r"><Swatch tincture="sable" />{t("Failed or suppressed")}<b>{formatNumber(stopped(hb))}</b></div>
            </div>
          )}
        </div>
      )}
    </section>
  );
}
