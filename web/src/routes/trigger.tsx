import { ArrowLeft, Pencil } from "lucide-react";
import { useMemo, useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { toast } from "sonner";

import { useTopics, useTrigger, useTriggerFirings, useUpdateTrigger } from "@/api/queries/audience";
import { useTemplates } from "@/api/queries/templates";
import { Mark, Status } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead, errorText } from "@/components/common";
import { templateName, topicName } from "@/components/pickers";
import { Button } from "@/components/ui/button";
import { formatDateTime, formatRelative } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { statusOf } from "@/lib/status";
import { useProject } from "@/lib/project";

import { TriggerDialog, triggerSummary } from "./triggers";

export default function TriggerDetail() {
  useLocale();
  const project = useProject();
  const navigate = useNavigate();
  const { id = "" } = useParams();
  const triggerQ = useTrigger(id);
  const firingsQ = useTriggerFirings(id);
  const templatesQ = useTemplates();
  const topicsQ = useTopics();
  const update = useUpdateTrigger();
  const [editing, setEditing] = useState(false);

  const firings = useMemo(() => firingsQ.data?.pages.flatMap((p) => p.data) ?? [], [firingsQ.data]);

  if (triggerQ.isError) return <ErrorState error={triggerQ.error} retry={() => void triggerQ.refetch()} />;
  if (firingsQ.isError) return <ErrorState error={firingsQ.error} retry={() => void firingsQ.refetch()} />;
  if (!triggerQ.data || !firingsQ.data) return <Loading rows={4} />;

  const trig = triggerQ.data;
  const templates = templatesQ.data?.data ?? [];
  const topics = topicsQ.data?.data ?? [];

  const toggle = async () => {
    try {
      const updated = await update.mutateAsync({ id: trig.id, body: { enabled: !trig.enabled } });
      toast.success(updated.enabled ? t("Trigger enabled") : t("Trigger disabled"), { description: updated.name });
    } catch (err) {
      toast.error(t("Could not change the trigger"), { description: errorText(err) });
    }
  };

  return (
    <>
      <p className="text-sm">
        <Link className="link inline-flex items-center gap-1" to={`/p/${project}/triggers`}>
          <ArrowLeft size={14} /> {t("Triggers")}
        </Link>
      </p>
      <PageHead
        eyebrow={<Status status={trig.enabled ? "enabled" : "disabled"} />}
        title={trig.name}
        sub={triggerSummary(trig, templates)}
        actions={
          <>
            <CurlButton path={`/v1/triggers/${trig.id}`} />
            <Button variant="secondary" onClick={() => void toggle()} disabled={update.isPending} data-testid="trigger-detail-toggle">
              {trig.enabled ? t("Disable") : t("Enable")}
            </Button>
            <Button onClick={() => setEditing(true)} data-testid="open-edit-trigger">
              <Pencil />{t("Edit trigger")}
            </Button>
          </>
        }
      />
      <dl className="dl max-w-2xl">
        <dt>{t("Event")}</dt>
        <dd><span className="mono">{trig.event_name}</span></dd>
        <dt>{t("Template")}</dt>
        <dd>{templateName(templates, trig.template_id)}</dd>
        <dt>{t("From")}</dt>
        <dd><span className="mono">{trig.from}</span></dd>
        <dt>{t("Topic")}</dt>
        <dd>{trig.topic_id ? topicName(topics, trig.topic_id) : t("Send regardless of topic")}</dd>
        <dt>{t("Created")}</dt>
        <dd title={trig.created_at}>{formatDateTime(trig.created_at)}</dd>
        <dt>{t("Trigger id")}</dt>
        <dd><span className="mono">{trig.id}</span></dd>
      </dl>

      <section className="section" aria-labelledby="firings-heading">
        <div className="section-head">
          <h2 id="firings-heading">{t("Firings")}</h2>
          <span className="meta">{tn(firings.length, "{count} shown")}</span>
        </div>
        {firings.length === 0 ? (
          <Empty title={t("No firings yet")}>{t("When an event matches this rule, the email herald queues shows up here.")}</Empty>
        ) : (
          <>
            <table className="table table-stack" aria-label={t("Trigger firings")} data-testid="trigger-firings-table">
              <colgroup>
                <col style={{ width: 130 }} />
                <col />
                <col style={{ width: 120 }} />
              </colgroup>
              <thead>
                <tr>
                  <th scope="col">{t("Status")}</th>
                  <th scope="col">{t("To and subject")}</th>
                  <th scope="col" className="num">{t("When")}</th>
                </tr>
              </thead>
              <tbody>
                {firings.map((e) => (
                  <tr key={e.id} onClick={() => void navigate(`/p/${project}/emails/${e.id}`)} data-testid="trigger-firing-row">
                    <td>
                      <span className="st"><Mark status={e.status} label="" />{statusOf(e.status).label}</span>
                    </td>
                    <td>
                      <div className="two">
                        <span>{e.to[0]}{e.to.length > 1 ? ` +${e.to.length - 1}` : ""}</span>
                        <span className="s">{e.subject}</span>
                      </div>
                    </td>
                    <td className="num subtle" data-sm="end" title={e.created_at}>{formatRelative(e.created_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
            {firingsQ.hasNextPage && (
              <div className="list-foot">
                <button type="button" className="link underline decoration-border-strong underline-offset-3" onClick={() => void firingsQ.fetchNextPage()} disabled={firingsQ.isFetchingNextPage} data-testid="load-more-firings">
                  {firingsQ.isFetchingNextPage ? t("Loading") : t("Load more")}
                </button>
              </div>
            )}
          </>
        )}
      </section>

      <TriggerDialog trigger={editing ? trig : null} templates={templates} topics={topics} onClose={() => setEditing(false)} />
    </>
  );
}
