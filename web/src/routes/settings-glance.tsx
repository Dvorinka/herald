import type { ReactNode } from "react";

import { useStats } from "@/api/queries/stats";
import { CapCells } from "@/components/brand/devices";
import { formatNumber, formatPercent } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";

/** The live picture beside a settings form: what the numbers being typed would do. */
function Glance({ title, children, foot }: { title: string; children: ReactNode; foot?: ReactNode }) {
  return (
    <aside className="glance" aria-label={title}>
      <h3>{title}</h3>
      <div className="glance-rows">{children}</div>
      {foot && <p>{foot}</p>}
    </aside>
  );
}

const DAYS = 45;

function Kept({ label, days, span }: { label: string; days: number; span: number }) {
  // A window that keeps anything at all shows at least one day.
  const on = days <= 0 ? 0 : Math.max(1, Math.round((days / span) * DAYS));
  return (
    <div className="kept">
      <div><span>{label}</span><b>{days <= 0 ? t("Nothing") : tn(days, "{count} day")}</b></div>
      <div className="kept-cells" aria-hidden="true">
        {Array.from({ length: DAYS }, (_, i) => <i key={i} data-on={i >= DAYS - on || undefined} />)}
      </div>
    </div>
  );
}

const wholeDays = (raw: string) => (/^\d+$/.test(raw.trim()) ? Number(raw) : 0);

export function RetentionGlance({ inbound, outbound }: { inbound: string; outbound: string }) {
  useLocale();
  const inn = wholeDays(inbound);
  const out = wholeDays(outbound);
  const span = Math.max(30, inn, out);
  return (
    <Glance title={t("What herald keeps")} foot={t("Metadata and events stay either way.")}>
      <Kept label={t("Raw inbound")} days={inn} span={span} />
      <Kept label={t("Outbound bodies")} days={out} span={span} />
      <div className="kept-axis"><span>{t("{count} days ago", { count: formatNumber(span) })}</span><span>{t("Today")}</span></div>
    </Glance>
  );
}

function Headroom({ label, rate, limit }: { label: string; rate: number; limit: number }) {
  const ok = limit > 0;
  return (
    <div className="kept">
      <div><span>{label}</span><b>{formatPercent(rate)}%</b></div>
      <CapCells used={ok ? rate : 0} cap={ok ? limit : 1} n={30} />
      <div className="kept-note">
        {!ok ? "-" : rate > limit ? t("Over the level, an alert goes out") : t("Alert at {limit}%", { limit: formatPercent(limit) })}
      </div>
    </div>
  );
}

export function AlertGlance({ bounce, complaint }: { bounce: string; complaint: string }) {
  useLocale();
  const stats = useStats("24h");
  const tot = stats.data?.totals;
  if (!tot) return null;
  const rate = (n: number) => (tot.sent > 0 ? n / tot.sent : 0);
  return (
    <Glance title={t("How close you are")} foot={t("Measured over the last 24 hours.")}>
      <Headroom label={t("Bounce rate")} rate={rate(tot.bounced)} limit={Number(bounce) / 100} />
      <Headroom label={t("Complaint rate")} rate={rate(tot.complained)} limit={Number(complaint) / 100} />
    </Glance>
  );
}

function Pace({ label, raw }: { label: string; raw: string }) {
  const perMinute = /^\d+$/.test(raw.trim()) ? Number(raw) : null;
  // Sixty cells are the sixty seconds of a minute; a slow limit leaves seconds without a turn.
  const lit = perMinute === null ? 0 : Math.min(60, perMinute);
  return (
    <div className="kept">
      <div><span>{label}</span><b>{perMinute === null ? t("Instance default") : perMinute === 0 ? t("No limit") : t("{count} a minute", { count: formatNumber(perMinute) })}</b></div>
      <div className="kept-cells pace" aria-hidden="true">
        {Array.from({ length: 60 }, (_, i) => <i key={i} data-on={Math.floor(((i + 1) * lit) / 60) > Math.floor((i * lit) / 60) || undefined} />)}
      </div>
      {perMinute !== null && perMinute > 0 && (
        <div className="kept-note">
          {perMinute >= 60 ? t("About {count} every second", { count: formatNumber(Math.round(perMinute / 60)) }) : t("One every {count} s", { count: formatNumber(Math.round(60 / perMinute)) })}
        </div>
      )}
    </div>
  );
}

export function RateGlance({ perKey, perProject }: { perKey: string; perProject: string }) {
  useLocale();
  return (
    <Glance title={t("One minute of requests")} foot={t("Each cell is one second.")}>
      <Pace label={t("Per API key")} raw={perKey} />
      <Pace label={t("Per project")} raw={perProject} />
    </Glance>
  );
}

/** Where a click goes first, with the settings as they stand in the form. */
export function LinkGlance({ enabled, host }: { enabled: boolean; host: string }) {
  useLocale();
  return (
    <Glance title={t("Where a click goes")} foot={enabled ? t("Recipients pass through herald and land on your page.") : t("Links leave exactly as you wrote them.")}>
      <ol className="hops">
        <li><span>{t("Your email")}</span></li>
        {enabled && <li data-on><span>{host || t("Instance host")}</span></li>}
        <li><span>{t("Your page")}</span></li>
      </ol>
    </Glance>
  );
}
