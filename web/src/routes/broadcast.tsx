import { ArrowLeft, Pause, Play, RotateCw, Square, X } from "lucide-react";
import { useState } from "react";
import { Link, useParams } from "react-router";
import { toast } from "sonner";

import type { Schemas } from "@/api/client";
import { useBroadcast, useBroadcastAction, useSegments, useTemplates, useTopics } from "@/api/queries";
import { Status } from "@/components/brand/marks";
import { CurlButton, ErrorState, Loading, PageHead, errorText } from "@/components/common";
import { templateName, topicName } from "@/components/pickers";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { formatDateTime, formatNumber } from "@/lib/format";
import { useProject } from "@/lib/project";

import { BroadcastStats, broadcastAudienceLine } from "./broadcasts";

type Broadcast = Schemas["Broadcast"];
type Action = "start" | "pause" | "resume" | "cancel";

function actionsFor(status: Broadcast["status"]): Action[] {
  switch (status) {
    case "draft":
    case "scheduled":
      return ["start", "cancel"];
    case "sending":
      return ["pause", "cancel"];
    case "paused":
      return ["resume", "cancel"];
    default:
      return [];
  }
}

export default function BroadcastDetail() {
  const project = useProject();
  const { id = "" } = useParams();
  const broadcastQ = useBroadcast(id);
  const templatesQ = useTemplates();
  const segmentsQ = useSegments();
  const topicsQ = useTopics();
  const action = useBroadcastAction();
  const [confirmCancel, setConfirmCancel] = useState(false);
  const [error, setError] = useState<string | null>(null);

  if (broadcastQ.isError) return <ErrorState error={broadcastQ.error} retry={() => void broadcastQ.refetch()} />;
  if (!broadcastQ.data) return <Loading rows={4} />;
  const b = broadcastQ.data;
  const templates = templatesQ.data?.data ?? [];
  const segments = segmentsQ.data?.data ?? [];
  const topics = topicsQ.data?.data ?? [];
  const segmentName = b.segment_id ? segments.find((s) => s.id === b.segment_id)?.name ?? b.segment_id : null;

  const run = async (which: Action) => {
    setError(null);
    try {
      const updated = await action.mutateAsync({ id: b.id, action: which });
      toast.success(`Broadcast ${which === "start" ? "started" : which === "pause" ? "paused" : which === "resume" ? "resumed" : "canceled"}`, {
        description: `${updated.name}: ${formatNumber(updated.recipient_count)} reached so far`,
      });
      setConfirmCancel(false);
    } catch (err) {
      setError(errorText(err));
      setConfirmCancel(false);
    }
  };

  return (
    <>
      <p className="text-sm">
        <Link className="link inline-flex items-center gap-1" to={`/p/${project}/broadcasts`}>
          <ArrowLeft size={14} /> Broadcasts
        </Link>
      </p>
      <PageHead
        eyebrow={<Status status={b.status} />}
        title={b.name}
        sub={broadcastAudienceLine(b, templates, segments, topics)}
        actions={<CurlButton path={`/v1/broadcasts/${b.id}`} />}
      />

      {b.warning && (
        <p className="text-sm text-gules-text" role="status" data-testid="broadcast-warning">{b.warning}</p>
      )}

      <section className="section" aria-labelledby="broadcast-stats-heading">
        <div className="section-head">
          <h2 id="broadcast-stats-heading">Results</h2>
          <span className="meta">{formatNumber(b.recipient_count)} reached</span>
        </div>
        <BroadcastStats broadcast={b} testId="broadcast-stats" />
        <dl className="dl mt-4 max-w-2xl">
          <dt>Template</dt>
          <dd>{templateName(templates, b.template_id)}</dd>
          <dt>From</dt>
          <dd><span className="mono">{b.from}</span></dd>
          <dt>Segment</dt>
          <dd>{segmentName ?? "None"}</dd>
          <dt>Topic</dt>
          <dd>{b.topic_id ? topicName(topics, b.topic_id) : "None"}</dd>
          {b.scheduled_at && (
            <>
              <dt>Scheduled</dt>
              <dd title={b.scheduled_at}>{formatDateTime(b.scheduled_at)}</dd>
            </>
          )}
          <dt>Created</dt>
          <dd title={b.created_at}>{formatDateTime(b.created_at)}</dd>
          <dt>Broadcast id</dt>
          <dd><span className="mono">{b.id}</span></dd>
        </dl>
      </section>

      {error && (
        <div className="notice t-gules mt-4" role="alert" data-testid="broadcast-action-error">
          <div className="title">That action did not fit</div>
          <p className="text">{error}</p>
        </div>
      )}

      <div className="mt-4 flex flex-wrap gap-2">
        {actionsFor(b.status).includes("start") && (
          <Button onClick={() => void run("start")} disabled={action.isPending} data-testid="broadcast-start">
            <Play />Start broadcast
          </Button>
        )}
        {actionsFor(b.status).includes("pause") && (
          <Button variant="secondary" onClick={() => void run("pause")} disabled={action.isPending} data-testid="broadcast-pause">
            <Pause />Pause
          </Button>
        )}
        {actionsFor(b.status).includes("resume") && (
          <Button onClick={() => void run("resume")} disabled={action.isPending} data-testid="broadcast-resume">
            <RotateCw />Resume
          </Button>
        )}
        {actionsFor(b.status).includes("cancel") && (
          <Button variant="danger" onClick={() => setConfirmCancel(true)} disabled={action.isPending} data-testid="broadcast-cancel">
            <Square />Cancel broadcast
          </Button>
        )}
        {actionsFor(b.status).length === 0 && <p className="text-sm text-fg-muted">This broadcast is {b.status}; no further actions fit.</p>}
      </div>

      <Dialog open={confirmCancel} onOpenChange={(open) => { if (!open) setConfirmCancel(false); }}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="cancel-broadcast-dialog">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">Cancel {b.name}</DialogTitle>
            <DialogDescription>Fan-out stops. Emails already queued still send.</DialogDescription>
          </DialogHeader>
          <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
            <Button variant="secondary" onClick={() => setConfirmCancel(false)}>
              <X />Keep sending
            </Button>
            <Button variant="danger" onClick={() => void run("cancel")} disabled={action.isPending} data-testid="confirm-cancel-broadcast">
              Cancel broadcast
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
