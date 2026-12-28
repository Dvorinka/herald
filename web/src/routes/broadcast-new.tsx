import { DateTimeField } from "@/components/ui/date-time-field";
import { ArrowLeft } from "lucide-react";
import { useMemo, useState, type FormEvent } from "react";
import { Link, useNavigate } from "react-router";
import { toast } from "sonner";

import type { Schemas } from "@/api/client";
import { useBroadcasts, useCreateBroadcast, useSegments, useTopics } from "@/api/queries/audience";
import { useTemplates } from "@/api/queries/templates";
import { ErrorState, Loading, PageHead, errorText } from "@/components/common";
import { Picker, templateOptions, topicOptions } from "@/components/pickers";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { t, tn, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";

export default function BroadcastNew() {
  useLocale();
  const project = useProject();
  const navigate = useNavigate();
  const templatesQ = useTemplates();
  const segmentsQ = useSegments();
  const topicsQ = useTopics();
  const broadcastsQ = useBroadcasts();
  const create = useCreateBroadcast();

  const [name, setName] = useState("");
  const [templateId, setTemplateId] = useState("");
  const [from, setFrom] = useState("");
  const [segmentId, setSegmentId] = useState("");
  const [topicId, setTopicId] = useState("");
  const [scheduledAt, setScheduledAt] = useState("");
  const [error, setError] = useState<string | null>(null);

  const templates = useMemo(() => templatesQ.data?.data ?? [], [templatesQ.data]);
  const segments = useMemo(() => segmentsQ.data?.data ?? [], [segmentsQ.data]);
  const topics = useMemo(() => topicsQ.data?.data ?? [], [topicsQ.data]);

  // Sensible defaults once the pickers load: first template, first segment.
  // Seeded independently: templates and segments arrive on separate
  // queries, and consuming the one-shot seed on whichever lands first
  // would leave the other picker empty (submit disabled forever).
  const [seededTpl, setSeededTpl] = useState(false);
  if (!seededTpl && templates.length > 0) {
    setSeededTpl(true);
    setTemplateId((v) => v || templates[0]?.id || "");
  }
  const [seededSeg, setSeededSeg] = useState(false);
  if (!seededSeg && segments.length > 0) {
    setSeededSeg(true);
    setSegmentId((v) => v || segments[0]?.id || "");
  }

  const audienceMissing = segmentId === "" && topicId === "";
  const ready = name.trim() !== "" && templateId !== "" && from.trim() !== "" && !audienceMissing && !create.isPending;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    const body: Schemas["CreateBroadcastRequest"] = {
      name: name.trim(),
      template_id: templateId,
      from: from.trim(),
      ...(segmentId ? { segment_id: segmentId } : {}),
      ...(topicId ? { topic_id: topicId } : {}),
      ...(scheduledAt ? { scheduled_at: new Date(scheduledAt).toISOString() } : {}),
    };
    try {
      const created = await create.mutateAsync(body);
      toast.success(t("Broadcast created"), { description: created.name });
      void navigate(`/p/${project}/broadcasts/${created.id}`);
    } catch (err) {
      setError(errorText(err));
    }
  };

  if (templatesQ.isError) return <ErrorState error={templatesQ.error} retry={() => void templatesQ.refetch()} />;
  if (!templatesQ.data || !segmentsQ.data || !topicsQ.data) return <Loading rows={4} />;

  return (
    <>
      <p className="text-sm">
        <Link className="link inline-flex min-h-6 items-center gap-1" to={`/p/${project}/broadcasts`}>
          <ArrowLeft size={14} /> {t("Broadcasts")}
        </Link>
      </p>
      <PageHead title={t("New broadcast")} sub={t("A draft until you start it, unless you schedule it. The from domain must be verified.")} />
      {templates.length === 0 ? (
        <p className="text-fg-muted" role="status">{t("No templates in this project yet. Create one before composing a broadcast.")}</p>
      ) : (
        <form className="grid max-w-xl gap-4" onSubmit={(e) => void submit(e)} data-testid="broadcast-form">
          <div className="field">
            <Label htmlFor="broadcast-name">{t("Name")}</Label>
            <Input id="broadcast-name" required value={name} onChange={(e) => setName(e.target.value)} placeholder="December product news" data-testid="broadcast-name" />
          </div>
          <div className="field">
            <Label htmlFor="broadcast-template">{t("Template")}</Label>
            <Picker id="broadcast-template" value={templateId} onChange={setTemplateId} options={templateOptions(templates)} testId="broadcast-template" />
          </div>
          <div className="field">
            <Label htmlFor="broadcast-from">{t("From")}</Label>
            <Input id="broadcast-from" required type="email" value={from} onChange={(e) => setFrom(e.target.value)} placeholder="billing@mail.acme.test" data-testid="broadcast-from" />
            <p className="field-help">{t("Its domain must be verified and sending-enabled in this project.")}</p>
          </div>
          <div className="field">
            <Label htmlFor="broadcast-segment">{t("Segment")}</Label>
            <Picker id="broadcast-segment" value={segmentId} onChange={setSegmentId} options={segments.map((s) => ({ id: s.id, label: `${s.name} (${s.contact_count})` }))} noneLabel={t("No segment")} testId="broadcast-segment" />
          </div>
          <div className="field">
            <Label htmlFor="broadcast-topic">{t("Topic")}</Label>
            <Picker id="broadcast-topic" value={topicId} onChange={setTopicId} options={topicOptions(topics)} noneLabel={t("No topic")} testId="broadcast-topic" />
            {audienceMissing && <p className="field-help" role="status">{t("Pick a segment and/or a topic: at least one audience is required.")}</p>}
          </div>
          <div className="field">
            <Label htmlFor="broadcast-scheduled">
              {t("Scheduled start")} <span className="text-fg-subtle">{t("optional")}</span>
            </Label>
            <DateTimeField id="broadcast-scheduled" value={scheduledAt} onChange={(e) => setScheduledAt(e.target.value)} data-testid="broadcast-scheduled" />
            <p className="field-help">{t("Leave empty to save as a draft and start it yourself.")}</p>
          </div>
          {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
          <div className="flex gap-2">
            <Button type="submit" disabled={!ready} data-testid="broadcast-submit">
              {create.isPending ? t("Creating") : scheduledAt ? t("Schedule broadcast") : t("Create draft")}
            </Button>
            <Button variant="secondary" type="button" onClick={() => void navigate(`/p/${project}/broadcasts`)}>
              {t("Cancel")}
            </Button>
          </div>
          {broadcastsQ.data && broadcastsQ.data.data.length > 0 && (
            <p className="field-help" data-testid="broadcast-existing-count">
              {tn(broadcastsQ.data.data.length, "{count} broadcast already in this project.")}
            </p>
          )}
        </form>
      )}
    </>
  );
}
