import { ArrowLeft, Pencil } from "lucide-react";
import { useMemo, useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { toast } from "sonner";

import { useTemplates, useTopics, useTrigger, useTriggerFirings, useUpdateTrigger } from "@/api/queries";
import { Mark, Status } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead, errorText } from "@/components/common";
import { templateName, topicName } from "@/components/pickers";
import { Button } from "@/components/ui/button";
import { formatDateTime, formatRelative } from "@/lib/format";
import { useProject } from "@/lib/project";

import { TriggerDialog, triggerSummary } from "./triggers";

export default function TriggerDetail() {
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

  const t = triggerQ.data;
  const templates = templatesQ.data?.data ?? [];
  const topics = topicsQ.data?.data ?? [];

  const toggle = async () => {
    try {
      const updated = await update.mutateAsync({ id: t.id, body: { enabled: !t.enabled } });
      toast.success(updated.enabled ? "Trigger enabled" : "Trigger disabled", { description: updated.name });
    } catch (err) {
      toast.error("Could not change the trigger", { description: errorText(err) });
    }
  };

  return (
    <>
      <p className="text-sm">
        <Link className="link inline-flex items-center gap-1" to={`/p/${project}/triggers`}>
          <ArrowLeft size={14} /> Triggers
        </Link>
      </p>
      <PageHead
        eyebrow={<Status status={t.enabled ? "enabled" : "disabled"} />}
        title={t.name}
        sub={triggerSummary(t, templates)}
        actions={
          <>
            <CurlButton path={`/v1/triggers/${t.id}`} />
            <Button variant="secondary" onClick={() => void toggle()} disabled={update.isPending} data-testid="trigger-detail-toggle">
              {t.enabled ? "Disable" : "Enable"}
            </Button>
            <Button onClick={() => setEditing(true)} data-testid="open-edit-trigger">
              <Pencil />Edit trigger
            </Button>
          </>
        }
      />
      <dl className="dl max-w-2xl">
        <dt>Event</dt>
        <dd><span className="mono">{t.event_name}</span></dd>
        <dt>Template</dt>
        <dd>{templateName(templates, t.template_id)}</dd>
        <dt>From</dt>
        <dd><span className="mono">{t.from}</span></dd>
        <dt>Topic</dt>
        <dd>{t.topic_id ? topicName(topics, t.topic_id) : "Send regardless of topic"}</dd>
        <dt>Created</dt>
        <dd title={t.created_at}>{formatDateTime(t.created_at)}</dd>
        <dt>Trigger id</dt>
        <dd><span className="mono">{t.id}</span></dd>
      </dl>

      <section className="section" aria-labelledby="firings-heading">
        <div className="section-head">
          <h2 id="firings-heading">Firings</h2>
          <span className="meta">{firings.length} shown</span>
        </div>
        {firings.length === 0 ? (
          <Empty title="No firings yet">When an event matches this rule, the email herald queues shows up here.</Empty>
        ) : (
          <>
            <table className="table table-stack" aria-label="Trigger firings" data-testid="trigger-firings-table">
              <colgroup>
                <col style={{ width: 130 }} />
                <col />
                <col style={{ width: 120 }} />
              </colgroup>
              <thead>
                <tr>
                  <th scope="col">Status</th>
                  <th scope="col">To and subject</th>
                  <th scope="col" className="num">When</th>
                </tr>
              </thead>
              <tbody>
                {firings.map((e) => (
                  <tr key={e.id} onClick={() => void navigate(`/p/${project}/emails/${e.id}`)} data-testid="trigger-firing-row">
                    <td>
                      <span className="st"><Mark status={e.status} label="" />{e.status}</span>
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
                  {firingsQ.isFetchingNextPage ? "Loading" : "Load more"}
                </button>
              </div>
            )}
          </>
        )}
      </section>

      <TriggerDialog trigger={editing ? t : null} templates={templates} topics={topics} onClose={() => setEditing(false)} />
    </>
  );
}
