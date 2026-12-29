import { ArrowLeft, Pause, Pencil, Play, RotateCw, Send, Square, X } from "lucide-react";
import { useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { toast } from "sonner";

import type { Schemas } from "@/api/client";
import { useBroadcast, useBroadcastAction, useSegments, useTopics } from "@/api/queries/audience";
import { useMe } from "@/api/queries/auth";
import { useTemplates } from "@/api/queries/templates";
import { Notice } from "@/components/brand/devices";
import { Status } from "@/components/brand/marks";
import { Tiles } from "@/components/brand/tiles";
import { InsightsPanel, PreflightPanel, TestSendDialog } from "@/components/campaign";
import { CurlButton, ErrorState, Loading, PageHead, errorText } from "@/components/common";
import { templateName, topicName } from "@/components/pickers";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { formatDateTime, formatNumber, formatPercent } from "@/lib/format";
import { t, tText, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";

import { BroadcastStats, broadcastAudienceLine, handedOver, share } from "./broadcasts";

type Broadcast = Schemas["Broadcast"];
type Action = "start" | "pause" | "resume" | "cancel";

const PAUSE_REASONS = new Map(Object.entries({
  complaint_rate: "Too many recipients reported this broadcast as spam. herald stopped it to protect your sender reputation.",
  bounce_rate: "Too many addresses bounced. herald stopped it to protect your sender reputation. Check where this list came from.",
  org_quota_exceeded: "The organization has used its sending quota. Resume once the quota is raised or renews.",
  checks_failed: "A required campaign check failed when this broadcast was due to start.",
}));

export default function BroadcastDetail() {
  useLocale();
  const project = useProject();
  const navigate = useNavigate();
  const { id = "" } = useParams();
  const me = useMe();
  const broadcastQ = useBroadcast(id);
  const templatesQ = useTemplates();
  const segmentsQ = useSegments();
  const topicsQ = useTopics();
  const action = useBroadcastAction();
  const [confirming, setConfirming] = useState<"cancel" | null>(null);
  const [testing, setTesting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  if (broadcastQ.isError) return <ErrorState error={broadcastQ.error} retry={() => void broadcastQ.refetch()} />;
  if (!broadcastQ.data) return <Loading rows={4} />;
  const b: Broadcast = broadcastQ.data;
  const templates = templatesQ.data?.data ?? [];
  const segments = segmentsQ.data?.data ?? [];
  const topics = topicsQ.data?.data ?? [];
  const waiting = b.status === "draft" || b.status === "scheduled";
  const live = waiting || b.status === "sending" || b.status === "paused";
  const over = handedOver(b);

  const run = async (which: Action) => {
    setError(null);
    try {
      const updated = await action.mutateAsync({ id: b.id, action: which });
      toast.success(t("Broadcast {state}", { state: which === "start" ? t("started") : which === "pause" ? t("paused") : which === "resume" ? t("resumed") : t("canceled") }), {
        description: t("{name}: {count} reached so far", { name: updated.name, count: formatNumber(updated.recipient_count) }),
      });
    } catch (err) {
      setError(errorText(err));
    }
    setConfirming(null);
  };
  const pct = (v: number) => `${formatPercent(share(b, v))}%`;

  return (
    <>
      <PageHead
        eyebrow={
          <>
            <Link className="link inline-flex items-center gap-1 text-sm" to={`/p/${project}/broadcasts`}><ArrowLeft size={14} /> {t("Broadcasts")}</Link>
            <Status status={b.status} />
          </>
        }
        title={b.name}
        sub={broadcastAudienceLine(b, templates, segments, topics)}
        actions={
          <>
            <CurlButton path={`/v1/broadcasts/${b.id}`} />
            {waiting && <Button variant="secondary" onClick={() => void navigate(`/p/${project}/broadcasts/${b.id}/edit`)} data-testid="broadcast-edit"><Pencil />{t("Edit")}</Button>}
            {waiting && <Button variant="secondary" onClick={() => setTesting(true)} data-testid="broadcast-test"><Send />{t("Send test")}</Button>}
            {live && <Button variant="danger" onClick={() => setConfirming("cancel")} disabled={action.isPending} data-testid="broadcast-cancel"><Square />{t("Cancel broadcast")}</Button>}
            {waiting && <Button onClick={() => void run("start")} disabled={action.isPending} data-testid="broadcast-start"><Play />{t("Start broadcast")}</Button>}
            {b.status === "sending" && <Button onClick={() => void run("pause")} disabled={action.isPending} data-testid="broadcast-pause"><Pause />{t("Pause")}</Button>}
            {b.status === "paused" && <Button onClick={() => void run("resume")} disabled={action.isPending} data-testid="broadcast-resume"><RotateCw />{t("Resume")}</Button>}
          </>
        }
      />

      {error && (
        <div className="notice t-gules mb-6" role="alert" data-testid="broadcast-action-error">
          <div className="title">{t("That action did not fit")}</div>
          <p className="text">{error}</p>
        </div>
      )}
      {b.status === "paused" && b.pause_reason && (
        <div className="mb-6" data-testid="broadcast-pause-reason">
          <Notice tincture="or" status="paused" title={t("herald paused this broadcast")}>{tText(PAUSE_REASONS.get(b.pause_reason) ?? b.pause_reason)}</Notice>
        </div>
      )}
      {b.warning && (
        <div className="mb-6" data-testid="broadcast-warning"><Notice tincture="or" status="warn" title={t("Check the audience")}>{b.warning}</Notice></div>
      )}

      <div className="campaign-grid">
        <div className="min-w-0">
          <div data-testid="broadcast-stats">
            {b.recipient_count > 0 ? (
              <>
                <Tiles label={t("Results")} tiles={[
                  { key: "delivered", label: t("Delivered"), value: pct(b.delivered_count), share: share(b, b.delivered_count), tincture: "vert", sub: t("{count} of {total} sent", { count: formatNumber(b.delivered_count), total: formatNumber(over) }) },
                  { key: "opened", label: t("Opened"), value: pct(b.unique_opened_count ?? 0), share: share(b, b.unique_opened_count ?? 0), tincture: "azure", sub: t("{count} people", { count: formatNumber(b.unique_opened_count ?? 0) }) },
                  { key: "clicked", label: t("Clicked"), value: pct(b.unique_clicked_count ?? 0), share: share(b, b.unique_clicked_count ?? 0), tincture: "purpure", sub: t("{count} people", { count: formatNumber(b.unique_clicked_count ?? 0) }) },
                  { key: "unsubscribed", label: t("Unsubscribed"), value: pct(b.unsubscribed_count), share: share(b, b.unsubscribed_count), tincture: "or", sub: t("{count} people", { count: formatNumber(b.unsubscribed_count) }) },
                ]} />
                <section className="section" aria-labelledby="broadcast-outcomes-heading">
                  <div className="section-head">
                    <h2 id="broadcast-outcomes-heading">{t("Outcomes")}</h2>
                    <span className="meta">{t("{count} reached", { count: formatNumber(b.recipient_count) })}</span>
                  </div>
                  <BroadcastStats broadcast={b} />
                </section>
                <InsightsPanel id={b.id} />
              </>
            ) : !waiting && <p className="text-fg-muted">{t("No fan-out yet; nobody has been reached.")}</p>}
            {waiting && <p className="sr-only">{t("No fan-out yet; nobody has been reached.")}</p>}
          </div>
          {waiting && <PreflightPanel id={b.id} />}
        </div>
        <aside className="ticket" aria-label={t("Broadcast details")}>
          <dl>
            <div><dt>{t("Template")}</dt><dd>{templateName(templates, b.template_id)}</dd></div>
            <div><dt>{t("From")}</dt><dd className="mono">{b.from}</dd></div>
            <div><dt>{t("Segment")}</dt><dd>{b.segment_id ? segments.find((s) => s.id === b.segment_id)?.name ?? b.segment_id : t("Everyone on the topic")}</dd></div>
            <div><dt>{t("Topic")}</dt><dd>{b.topic_id ? topicName(topics, b.topic_id) : t("No topic")}</dd></div>
            <div><dt>{t("Pace")}</dt><dd>{b.throttle_per_hour ? t("{count} per hour", { count: formatNumber(b.throttle_per_hour) }) : t("As fast as possible")}</dd></div>
            {b.utm && <div><dt>{t("Campaign tags")}</dt><dd className="mono">{[b.utm.source, b.utm.medium, b.utm.campaign].filter(Boolean).join(" / ")}</dd></div>}
            {b.scheduled_at && <div><dt>{t("Scheduled")}</dt><dd>{formatDateTime(b.scheduled_at)}</dd></div>}
            <div><dt>{t("Created")}</dt><dd>{formatDateTime(b.created_at)}</dd></div>
          </dl>
          <p className="ticket-id mono">{b.id}</p>
        </aside>
      </div>

      {testing && <TestSendDialog id={b.id} open onClose={() => setTesting(false)} defaultTo={me.data?.user.email ?? ""} />}
      <Dialog open={confirming === "cancel"} onOpenChange={(open) => { if (!open) setConfirming(null); }}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="cancel-broadcast-dialog">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">{t("Cancel {name}", { name: b.name })}</DialogTitle>
            <DialogDescription>{t("Fan-out stops. Emails already queued still send.")}</DialogDescription>
          </DialogHeader>
          <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
            <Button variant="secondary" onClick={() => setConfirming(null)}><X />{t("Keep it")}</Button>
            <Button variant="danger" onClick={() => void run("cancel")} disabled={action.isPending} data-testid="confirm-cancel-broadcast">{t("Cancel broadcast")}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
