import { ArrowLeft } from "lucide-react";
import { useMemo } from "react";
import { Link, useParams } from "react-router";

import { useSegment, useSegmentContacts, useTopics } from "@/api/queries/audience";
import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { summarizeDefinition } from "@/lib/audience";
import { formatNumber, formatRelative } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";

export default function SegmentContacts() {
  useLocale();
  const project = useProject();
  const { id = "" } = useParams();
  const segment = useSegment(id);
  const members = useSegmentContacts(id);
  const topics = useTopics();
  const rows = useMemo(() => members.data?.pages.flatMap((p) => p.data) ?? [], [members.data]);
  const topicNameOf = (tid: string) => topics.data?.data.find((x) => x.id === tid)?.name ?? tid;

  if (segment.isError) return <ErrorState error={segment.error} retry={() => void segment.refetch()} />;
  if (members.isError) return <ErrorState error={members.error} retry={() => void members.refetch()} />;
  if (!segment.data || !members.data) return <Loading rows={4} />;

  const seg = segment.data;
  return (
    <>
      <p className="text-sm">
        <Link className="link inline-flex items-center gap-1" to={`/p/${project}/segments`}>
          <ArrowLeft size={14} /> {t("Segments & topics")}
        </Link>
      </p>
      <PageHead
        title={seg.name}
        sub={summarizeDefinition(seg.definition, topicNameOf)}
        actions={<CurlButton path={`/v1/segments/${seg.id}/contacts`} />}
      />
      <div className="mb-4">
        <span className="text-3xl font-semibold tabular-nums" data-testid="segment-member-count">{formatNumber(seg.contact_count)}</span>{" "}
        <span className="text-fg-muted">{t("contacts match right now")}</span>
      </div>
      {rows.length === 0 ? (
        <Empty title={t("No contacts match yet")}>{t("When a contact fits this definition, they show up here.")}</Empty>
      ) : (
        <section className="section" aria-labelledby="members-heading">
          <div className="section-head">
            <h2 id="members-heading">{t("Matching contacts")}</h2>
            <span className="meta">{tn(rows.length, "{count} shown")}</span>
          </div>
          <table className="table table-stack table-plain" aria-label={t("Contacts in segment")} data-testid="segment-contacts-table">
            <colgroup>
              <col />
              <col style={{ width: "42%" }} className="hide-sm" />
              <col style={{ width: 120 }} />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">{t("Email")}</th>
                <th scope="col" data-sm="hide">{t("Properties")}</th>
                <th scope="col" className="num" data-sm="end">{t("Added")}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((c) => (
                <tr key={c.id} data-testid="segment-contact-row">
                  <td>
                    <span className="mono" style={{ overflowWrap: "anywhere", whiteSpace: "normal" }}>{c.email_address}</span>
                  </td>
                  <td data-sm="hide">
                    <span className="subtle" style={{ overflowWrap: "anywhere", whiteSpace: "normal" }}>
                      {Object.entries(c.properties).map(([k, v]) => `${k}=${typeof v === "string" ? v : JSON.stringify(v)}`).join(" · ") || t("No properties")}
                    </span>
                  </td>
                  <td className="num subtle" data-sm="end" title={c.created_at}>{formatRelative(c.created_at)}</td>
                </tr>
              ))}
            </tbody>
          </table>
          {members.hasNextPage && (
            <div className="list-foot">
              <button type="button" className="link underline decoration-border-strong underline-offset-3" onClick={() => void members.fetchNextPage()} disabled={members.isFetchingNextPage} data-testid="load-more-members">
                {members.isFetchingNextPage ? t("Loading") : t("Load more")}
              </button>
            </div>
          )}
        </section>
      )}
    </>
  );
}
