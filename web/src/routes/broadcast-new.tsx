import { DateTimeField } from "@/components/ui/date-time-field";
import { ArrowLeft } from "lucide-react";
import { useMemo, useState, type FormEvent, type ReactNode } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { toast } from "sonner";

import type { Schemas } from "@/api/client";
import { useBroadcast, useCreateBroadcast, useSegments, useTopics } from "@/api/queries/audience";
import { useUpdateBroadcast } from "@/api/queries/campaigns";
import { useTemplates } from "@/api/queries/templates";
import { ErrorState, Loading, PageHead, Seg, errorText } from "@/components/common";
import { Picker, templateOptions, topicOptions } from "@/components/pickers";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { formatDateTime, formatNumber } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";

type Broadcast = Schemas["Broadcast"];

/** An ISO time as the value a datetime-local input takes, in the viewer's zone. */
export function toLocalInput(isoTime: string | null | undefined): string {
  if (!isoTime) return "";
  const d = new Date(isoTime);
  return new Date(d.getTime() - d.getTimezoneOffset() * 60_000).toISOString().slice(0, 16);
}

/** New broadcast, or the same form over an existing draft at /broadcasts/:id/edit. */
export default function BroadcastNew() {
  useLocale();
  const { id } = useParams();
  const current = useBroadcast(id);
  const templates = useTemplates();
  const segments = useSegments();
  const topics = useTopics();
  const failed = [current, templates, segments, topics].find((q) => q.isError);
  if (failed) return <ErrorState error={failed.error} retry={() => void failed.refetch()} />;
  if (!templates.data || !segments.data || !topics.data || (id && !current.data)) return <Loading rows={4} />;
  return <Composer key={id ?? "new"} current={id ? current.data : undefined} templates={templates.data.data} segments={segments.data.data} topics={topics.data.data} />;
}

function Step({ n, title, children }: { n: number; title: string; children: ReactNode }) {
  return (
    <fieldset className="phase">
      <legend><span className="phase-n" aria-hidden="true">{n}</span>{title}</legend>
      <div className="grid gap-4">{children}</div>
    </fieldset>
  );
}

function Composer({ current, templates, segments, topics }: { current?: Broadcast; templates: Schemas["TemplateSummary"][]; segments: Schemas["Segment"][]; topics: Schemas["Topic"][] }) {
  const project = useProject();
  const navigate = useNavigate();
  const create = useCreateBroadcast();
  const update = useUpdateBroadcast();
  const [name, setName] = useState(current?.name ?? "");
  const [templateId, setTemplateId] = useState(current?.template_id ?? templates[0]?.id ?? "");
  const [from, setFrom] = useState(current?.from ?? "");
  const [segmentId, setSegmentId] = useState(current ? current.segment_id ?? "" : segments[0]?.id ?? "");
  const [topicId, setTopicId] = useState(current?.topic_id ?? "");
  const [scheduledAt, setScheduledAt] = useState(toLocalInput(current?.scheduled_at));
  const [paced, setPaced] = useState<"fast" | "paced">(current?.throttle_per_hour ? "paced" : "fast");
  const [perHour, setPerHour] = useState(String(current?.throttle_per_hour ?? 1000));
  const [tagged, setTagged] = useState(Boolean(current?.utm));
  const [utm, setUtm] = useState({ source: current?.utm?.source ?? "herald", medium: current?.utm?.medium ?? "email", campaign: current?.utm?.campaign ?? "" });
  const [error, setError] = useState<string | null>(null);

  const template = useMemo(() => templates.find((x) => x.id === templateId), [templates, templateId]);
  const segment = segments.find((x) => x.id === segmentId);
  const topic = topics.find((x) => x.id === topicId);
  const audienceMissing = segmentId === "" && topicId === "";
  const pace = Number(perHour);
  const paceOk = paced === "fast" || (Number.isInteger(pace) && pace >= 1 && pace <= 1_000_000);
  const busy = create.isPending || update.isPending;
  const ready = name.trim() !== "" && templateId !== "" && from.trim() !== "" && !audienceMissing && paceOk && !busy;
  const hours = paced === "paced" && paceOk && segment ? Math.ceil(segment.contact_count / pace) : 0;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    const shared = {
      name: name.trim(),
      template_id: templateId,
      from: from.trim(),
      utm: tagged ? { source: utm.source.trim(), medium: utm.medium.trim(), campaign: utm.campaign.trim() || name.trim() } : null,
      throttle_per_hour: paced === "paced" ? pace : null,
    };
    const when = scheduledAt ? new Date(scheduledAt).toISOString() : null;
    try {
      const saved = current
        ? await update.mutateAsync({ id: current.id, body: { ...shared, segment_id: segmentId || null, topic_id: topicId || null, scheduled_at: when } })
        : await create.mutateAsync({ ...shared, ...(segmentId ? { segment_id: segmentId } : {}), ...(topicId ? { topic_id: topicId } : {}), ...(when ? { scheduled_at: when } : {}) });
      toast.success(current ? t("Broadcast saved") : t("Broadcast created"), { description: saved.name });
      void navigate(`/p/${project}/broadcasts/${saved.id}`);
    } catch (err) {
      setError(errorText(err));
    }
  };

  return (
    <>
      <PageHead
        eyebrow={<Link className="link inline-flex min-h-6 items-center gap-1 text-sm" to={`/p/${project}/broadcasts`}><ArrowLeft size={14} /> {t("Broadcasts")}</Link>}
        title={current ? t("Edit broadcast") : t("New broadcast")}
        sub={t("Saved as a draft. You review the checks and a preview before anything is sent.")}
      />
      {templates.length === 0 ? (
        <p className="text-fg-muted" role="status">{t("No templates in this project yet. Create one before composing a broadcast.")}</p>
      ) : (
        <form className="campaign-grid" onSubmit={(e) => void submit(e)} data-testid="broadcast-form">
          <div className="grid gap-10">
            <Step n={1} title={t("Message")}>
              <div className="field">
                <Label htmlFor="broadcast-name">{t("Name")}</Label>
                <Input id="broadcast-name" required maxLength={120} value={name} onChange={(e) => setName(e.target.value)} placeholder="December product news" data-testid="broadcast-name" />
              </div>
              <div className="pair">
                <div className="field">
                  <Label htmlFor="broadcast-template">{t("Template")}</Label>
                  <Picker id="broadcast-template" value={templateId} onChange={setTemplateId} options={templateOptions(templates)} testId="broadcast-template" />
                </div>
                <div className="field">
                  <Label htmlFor="broadcast-from">{t("From")}</Label>
                  <Input id="broadcast-from" required type="email" value={from} onChange={(e) => setFrom(e.target.value)} placeholder="billing@mail.acme.test" data-testid="broadcast-from" />
                </div>
              </div>
              <p className="field-help">{t("The from domain must be verified and sending-enabled in this project.")}</p>
            </Step>
            <Step n={2} title={t("Audience")}>
              <div className="pair">
                <div className="field">
                  <Label htmlFor="broadcast-segment">{t("Segment")}</Label>
                  <Picker id="broadcast-segment" value={segmentId} onChange={setSegmentId} options={segments.map((s) => ({ id: s.id, label: `${s.name} (${s.contact_count})` }))} noneLabel={t("No segment")} testId="broadcast-segment" />
                </div>
                <div className="field">
                  <Label htmlFor="broadcast-topic">{t("Topic")}</Label>
                  <Picker id="broadcast-topic" value={topicId} onChange={setTopicId} options={topicOptions(topics)} noneLabel={t("No topic")} testId="broadcast-topic" />
                </div>
              </div>
              <p className="field-help" role="status">
                {audienceMissing
                  ? t("Pick a segment and/or a topic: at least one audience is required.")
                  : topicId === ""
                    ? t("Pick a topic for marketing mail: it limits the audience to people who subscribed to it.")
                    : t("Only contacts subscribed to this topic receive it. Unsubscribed contacts are always left out.")}
              </p>
            </Step>
            <Step n={3} title={t("Delivery")}>
              <div className="field">
                <Label htmlFor="broadcast-scheduled">{t("Scheduled start")} <span className="text-fg-subtle">{t("optional")}</span></Label>
                <DateTimeField id="broadcast-scheduled" value={scheduledAt} onChange={(e) => setScheduledAt(e.target.value)} data-testid="broadcast-scheduled" />
                <p className="field-help">{t("Leave empty to save as a draft and start it yourself.")}</p>
              </div>
              <div className="field">
                <span className="field-label">{t("Pace")}</span>
                <div className="flex flex-wrap items-center gap-3">
                  <Seg label={t("Pace")} value={paced} onChange={setPaced} options={[{ value: "fast", label: t("As fast as possible") }, { value: "paced", label: t("Spread out") }]} />
                  {paced === "paced" && (
                    <span className="inline-flex items-center gap-2 text-sm text-fg-muted">
                      <Input aria-label={t("Contacts per hour")} inputMode="numeric" className="w-28" value={perHour} onChange={(e) => setPerHour(e.target.value)} aria-invalid={!paceOk} data-testid="broadcast-pace" />
                      {t("per hour")}
                    </span>
                  )}
                </div>
                {paced === "paced" && <p className="field-help">{paceOk ? hours > 0 ? tn(hours, "About {count} hour to reach everyone. A slow start is kinder to a new domain.") : t("A slow start is kinder to a new domain.") : t("Enter a whole number from 1 to 1,000,000.")}</p>}
              </div>
              <div className="field">
                <div className="flex items-start gap-2 text-sm leading-normal"><Checkbox id="broadcast-utm-check" className="mt-0.5" checked={tagged} onCheckedChange={setTagged} data-testid="broadcast-utm" /><label htmlFor="broadcast-utm-check" className="cursor-pointer">{t("Tag links for web analytics (UTM)")}</label></div>
                {tagged && (
                  <div className="trio">
                    {(["source", "medium", "campaign"] as const).map((k) => (
                      <div className="field" key={k}>
                        <Label htmlFor={`utm-${k}`} className="mono">utm_{k}</Label>
                        <Input id={`utm-${k}`} maxLength={100} value={utm[k]} placeholder={k === "campaign" ? name.trim() : undefined} onChange={(e) => setUtm((v) => ({ ...v, [k]: e.target.value }))} />
                      </div>
                    ))}
                  </div>
                )}
              </div>
            </Step>
          </div>
          <aside className="ticket" aria-label={t("Summary")}>
            <p className="ticket-n"><b>{segment ? formatNumber(segment.contact_count) : "-"}</b><span>{segment ? t("contacts in the segment") : topic ? t("everyone subscribed to {topic}", { topic: topic.name }) : t("no audience yet")}</span></p>
            <dl>
              <div><dt>{t("Subject")}</dt><dd>{template?.subject ?? "-"}</dd></div>
              <div><dt>{t("From")}</dt><dd className="mono">{from.trim() || "-"}</dd></div>
              <div><dt>{t("Topic")}</dt><dd>{topic?.name ?? t("No topic")}</dd></div>
              <div><dt>{t("Starts")}</dt><dd>{scheduledAt ? formatDateTime(new Date(scheduledAt).toISOString()) : t("When you start it")}</dd></div>
            </dl>
            {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
            <div className="grid gap-2">
              <Button type="submit" disabled={!ready} data-testid="broadcast-submit">{busy ? t("Saving") : current ? t("Save changes") : scheduledAt ? t("Schedule broadcast") : t("Save and review")}</Button>
              <Button variant="secondary" type="button" onClick={() => void navigate(current ? `/p/${project}/broadcasts/${current.id}` : `/p/${project}/broadcasts`)}>{t("Cancel")}</Button>
            </div>
          </aside>
        </form>
      )}
    </>
  );
}
