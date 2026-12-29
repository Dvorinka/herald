import type { Schemas } from "@/api/client";
import { formatNumber, formatPercent } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";

import { Meter } from "./devices";
import { Mark } from "./marks";

export type GroupKind = "domain" | "tag" | "provider" | "template" | "topic";

/** Who sent the most, and how it landed: one bar per group, longest first. */
export function GroupsTable({ stats, title, column, kind, onPick, testId, rowTestId }: { stats: Schemas["Stats"]; title: string; column: string; kind: GroupKind; onPick: (key: string) => void; testId: string; rowTestId: string }) {
  useLocale();
  const groups = (stats.groups ?? []).toSorted((a, b) => b.totals.sent - a.totals.sent);
  const most = Math.max(1, ...groups.map((g) => g.totals.sent));
  const filterable = kind === "domain" || kind === "tag";
  return (
    <section className="section card" aria-label={t("Grouped stats")}>
      <div className="card-head">
        <h2>{title}</h2>
        <span className="meta">{tn(groups.length, "{count} group")}</span>
      </div>
      {groups.length === 0 ? (
        <p className="text-sm text-fg-muted">{t("No groups match the current filters.")}</p>
      ) : (
        <table className="table table-stack groups" aria-label={t("Stats groups")} data-testid={testId}>
          <colgroup>
            <col style={{ width: "24%" }} />
            <col />
            <col style={{ width: 100 }} />
            <col style={{ width: 110 }} />
            <col style={{ width: 110 }} />
            <col style={{ width: 110 }} />
          </colgroup>
          <thead>
            <tr>
              <th scope="col">{column}</th>
              <th scope="col"><span className="sr-only">{t("Outcomes")}</span></th>
              <th scope="col" className="num">{t("Sent")}</th>
              <th scope="col" className="num">{t("Delivered")}</th>
              <th scope="col" className="num">{t("Bounced")}</th>
              <th scope="col" className="num">{t("Complained")}</th>
            </tr>
          </thead>
          <tbody>
            {groups.map((g) => {
              const c = g.totals;
              const rate = (n: number) => (c.sent > 0 ? n / c.sent : 0);
              const bounceOver = rate(c.bounced) > stats.thresholds.bounce_rate;
              const complaintOver = rate(c.complained) > stats.thresholds.complaint_rate;
              return (
                <tr key={g.key} data-testid={rowTestId}>
                  <td>
                    {filterable ? (
                      <button type="button" className="font-medium hover:underline" onClick={() => onPick(g.key)} title={kind === "domain" ? t("Filter by this domain") : t("Filter by this tag")}>{g.key}</button>
                    ) : (
                      <span className="font-medium">{g.key}</span>
                    )}
                  </td>
                  <td data-sm="hide">
                    <div className="groups-bar" style={{ width: `${Math.max(3, (c.sent / most) * 100)}%` }}>
                      <Meter
                        label={t("{delivered} delivered, {bounced} bounced, {complained} complained, {stopped} failed or suppressed", { delivered: formatNumber(c.delivered), bounced: formatNumber(c.bounced), complained: formatNumber(c.complained), stopped: formatNumber(c.failed + c.suppressed) })}
                        parts={[
                          { key: "d", label: "Delivered", value: c.delivered, tincture: "vert" },
                          { key: "c", label: "Complained", value: c.complained, tincture: "purpure" },
                          { key: "b", label: "Bounced", value: c.bounced, tincture: "gules" },
                          { key: "s", label: "Stopped", value: c.failed + c.suppressed, tincture: "sable" },
                        ]}
                      />
                    </div>
                  </td>
                  <td className="num" data-sm="end">{formatNumber(c.sent)}</td>
                  <td className="num" data-sm="hide">{formatPercent(rate(c.delivered))}%</td>
                  <td className="num" data-sm="hide">{bounceOver && <Mark status="warn" label={t("Over the bounce alert threshold")} />} {formatPercent(rate(c.bounced))}%</td>
                  <td className="num" data-sm="hide">{complaintOver && <Mark status="warn" label={t("Over the complaint alert threshold")} />} {formatPercent(rate(c.complained))}%</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      )}
    </section>
  );
}
