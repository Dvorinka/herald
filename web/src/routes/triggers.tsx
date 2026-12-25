import { Pencil, Plus, Search, Trash2, X } from "lucide-react";
import { useMemo, useRef, useState, type FormEvent } from "react";
import { useNavigate } from "react-router";
import { toast } from "sonner";

import type { Schemas } from "@/api/client";
import { useCreateTrigger, useDeleteTrigger, useTopics, useTriggers, useUpdateTrigger } from "@/api/queries/audience";
import { useTemplates } from "@/api/queries/templates";
import { Status } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead, errorText, useListKeys } from "@/components/common";
import { Picker, templateName, templateOptions, topicName, topicOptions } from "@/components/pickers";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { filterObjectToRows, filterRowsToObject, formatDelay, type FilterRow } from "@/lib/audience";
import { formatNumber, formatRelative } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";

type Trigger = Schemas["Trigger"];

export function triggerSummary(trig: Trigger, templates: Schemas["TemplateSummary"][]): string {
  const filter = filterRowsToObject(filterObjectToRows(trig.filter));
  const entries = Object.entries(filter);
  const when = entries.length > 0 ? t(" and {conditions}", { conditions: entries.map(([k, v]) => t("{key} is {value}", { key: k, value: typeof v === "string" ? v : JSON.stringify(v) })).join(", ") }) : "";
  return `${t("When {event} arrives", { event: trig.event_name })}${when}${t(", wait {delay}, then send {template}", { delay: formatDelay(trig.delay_seconds), template: templateName(templates, trig.template_id) })}`;
}

function SwitchButton({ checked, onToggle, label, testId }: { checked: boolean; onToggle: () => void; label: string; testId: string }) {
  return (
    <button type="button" role="switch" aria-checked={checked} aria-label={label} className={`switch ${checked ? "on" : ""}`} onClick={(e) => { e.stopPropagation(); onToggle(); }} data-testid={testId} />
  );
}

export function TriggerDialog({ trigger, templates, topics, onClose }: { trigger: Trigger | "new" | null; templates: Schemas["TemplateSummary"][]; topics: Schemas["Topic"][]; onClose: () => void }) {
  useLocale();
  const create = useCreateTrigger();
  const update = useUpdateTrigger();
  const [name, setName] = useState("");
  const [eventName, setEventName] = useState("");
  const [filterRows, setFilterRows] = useState<FilterRow[]>([]);
  const [templateId, setTemplateId] = useState("");
  const [from, setFrom] = useState("");
  const [topicId, setTopicId] = useState("");
  const [delay, setDelay] = useState("0");
  const [enabled, setEnabled] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [seen, setSeen] = useState(trigger);
  if (seen !== trigger) {
    setSeen(trigger);
    setError(null);
    if (trigger && trigger !== "new") {
      setName(trigger.name);
      setEventName(trigger.event_name);
      setFilterRows(filterObjectToRows(trigger.filter));
      setTemplateId(trigger.template_id);
      setFrom(trigger.from);
      setTopicId(trigger.topic_id ?? "");
      setDelay(String(trigger.delay_seconds));
      setEnabled(trigger.enabled);
    } else {
      setName("");
      setEventName("");
      setFilterRows([]);
      setTemplateId(templates[0]?.id ?? "");
      setFrom("");
      setTopicId("");
      setDelay("0");
      setEnabled(true);
    }
  }
  const pending = create.isPending || update.isPending;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    const delaySeconds = Number(delay);
    // SAFETY: the generated filter type is Record<string, never> for a free-form object; the rows were just built as key/value pairs.
    const filter = filterRowsToObject(filterRows) as Schemas["CreateTriggerRequest"]["filter"];
    try {
      if (trigger === "new") {
        const created = await create.mutateAsync({
          name: name.trim(),
          event_name: eventName.trim(),
          filter,
          template_id: templateId,
          from: from.trim(),
          ...(topicId ? { topic_id: topicId } : {}),
          delay_seconds: delaySeconds,
          enabled,
        });
        toast.success(t("Trigger created"), { description: created.enabled ? t("Waiting for its event") : t("Created disabled") });
      } else if (trigger) {
        await update.mutateAsync({
          id: trigger.id,
          body: {
            name: name.trim(),
            event_name: eventName.trim(),
            filter,
            template_id: templateId,
            from: from.trim(),
            topic_id: topicId || null,
            delay_seconds: delaySeconds,
            enabled,
          },
        });
        toast.success(t("Trigger saved"), { description: name.trim() });
      }
      onClose();
    } catch (err) {
      setError(errorText(err));
    }
  };

  return (
    <Dialog open={trigger !== null} onOpenChange={(open) => { if (!open) onClose(); }}>
      <DialogContent className="max-h-[calc(100vh-2rem)] gap-5 overflow-y-auto rounded-[20px] p-6 sm:max-w-xl" data-testid="trigger-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{trigger === "new" ? t("New trigger") : t("Edit trigger")}</DialogTitle>
          <DialogDescription>{t("One app event in, one template send out. No workflow steps.")}</DialogDescription>
        </DialogHeader>
        <form id="trigger-form" className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <div className="field">
            <Label htmlFor="trigger-name">{t("Name")}</Label>
            <Input id="trigger-name" required value={name} onChange={(e) => setName(e.target.value)} placeholder="Welcome new signups" data-testid="trigger-name" />
          </div>
          <div className="field">
            <Label htmlFor="trigger-event">{t("Event name")}</Label>
            <Input id="trigger-event" required value={eventName} onChange={(e) => setEventName(e.target.value)} placeholder="user.signed_up" data-testid="trigger-event" />
            <p className="field-help">{t("A dotted lowercase name like ")}<span className="mono">invoice.overdue</span>{t(". System prefixes such as ")}<span className="mono">email.</span>{t(" are reserved.")}</p>
          </div>
          <div className="grid gap-3">
            <span className="field-label">{t("Filter: event property equals")}</span>
            {filterRows.map((row, i) => (
              <div className="flex flex-wrap items-end gap-2" key={i} data-testid={`trigger-filter-${i}`}>
                <div className="field min-w-28 flex-1">
                  <Label htmlFor={`filter-key-${i}`}>{t("Property")}</Label>
                  <Input id={`filter-key-${i}`} value={row.key} onChange={(e) => setFilterRows(filterRows.map((r, j) => (j === i ? { ...r, key: e.target.value } : r)))} placeholder="plan" data-testid={`trigger-filter-key-${i}`} />
                </div>
                <div className="field min-w-28 flex-1">
                  <Label htmlFor={`filter-value-${i}`}>{t("Value")}</Label>
                  <Input id={`filter-value-${i}`} value={row.value} onChange={(e) => setFilterRows(filterRows.map((r, j) => (j === i ? { ...r, value: e.target.value } : r)))} placeholder="pro" data-testid={`trigger-filter-value-${i}`} />
                </div>
                <Button variant="ghost" size="icon" aria-label={t("Remove filter row {index}", { index: i + 1 })} onClick={() => setFilterRows(filterRows.filter((_, j) => j !== i))} data-testid={`trigger-filter-remove-${i}`}>
                  <X />
                </Button>
              </div>
            ))}
            <div>
              <Button variant="secondary" size="sm" onClick={() => setFilterRows([...filterRows, { key: "", value: "" }])} data-testid="trigger-add-filter">
                <Plus />{t("Add filter row")}
              </Button>
            </div>
            <p className="field-help">{t("Every row must equal the event property. No rows matches every such event.")}</p>
          </div>
          <div className="field">
            <Label htmlFor="trigger-template">{t("Template")}</Label>
            <Picker id="trigger-template" value={templateId} onChange={setTemplateId} options={templateOptions(templates)} testId="trigger-template" />
          </div>
          <div className="field">
            <Label htmlFor="trigger-from">{t("From")}</Label>
            <Input id="trigger-from" required type="email" value={from} onChange={(e) => setFrom(e.target.value)} placeholder="billing@mail.acme.test" data-testid="trigger-from" />
          </div>
          <div className="field">
            <Label htmlFor="trigger-topic">{t("Topic")}</Label>
            <Picker id="trigger-topic" value={topicId} onChange={setTopicId} options={topicOptions(topics)} noneLabel={t("Send regardless of topic")} testId="trigger-topic" />
            <p className="field-help">{t("With a topic set, only contacts explicitly subscribed to it receive the send.")}</p>
          </div>
          <div className="field">
            <Label htmlFor="trigger-delay">{t("Delay (seconds)")}</Label>
            <Input id="trigger-delay" type="number" min={0} max={2592000} value={delay} onChange={(e) => setDelay(e.target.value)} data-testid="trigger-delay" />
            <p className="field-help">{t("0 sends immediately. Up to 30 days (2592000).")}</p>
          </div>
          <div className="flex items-center gap-3">
            <SwitchButton checked={enabled} onToggle={() => setEnabled(!enabled)} label={t("Trigger enabled")} testId="trigger-enabled" />
            <span className="text-sm">{enabled ? t("Enabled") : t("Disabled")}</span>
          </div>
          {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        </form>
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={onClose}>{t("Cancel")}</Button>
          <Button type="submit" form="trigger-form" disabled={name.trim() === "" || eventName.trim() === "" || templateId === "" || from.trim() === "" || pending} data-testid="trigger-submit">
            {trigger === "new" ? t("Create trigger") : t("Save trigger")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function DeleteTriggerDialog({ trigger, onClose }: { trigger: Trigger | null; onClose: () => void }) {
  useLocale();
  const remove = useDeleteTrigger();
  const [error, setError] = useState<string | null>(null);
  const submit = async () => {
    if (!trigger) return;
    setError(null);
    try {
      await remove.mutateAsync(trigger.id);
      toast.success(t("Trigger deleted"), { description: trigger.name });
      onClose();
    } catch (err) {
      setError(errorText(err));
    }
  };
  return (
    <Dialog open={trigger !== null} onOpenChange={(open) => { if (!open) onClose(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="delete-trigger-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Delete {name}", { name: trigger?.name ?? t("trigger") })}</DialogTitle>
          <DialogDescription>{t("Matching events will no longer send this template. Emails already sent stay in the log.")}</DialogDescription>
        </DialogHeader>
        {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={onClose}>{t("Cancel")}</Button>
          <Button variant="danger" onClick={() => void submit()} disabled={remove.isPending} data-testid="confirm-delete-trigger">
            {remove.isPending ? t("Deleting") : t("Delete trigger")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export default function Triggers() {
  useLocale();
  const project = useProject();
  const navigate = useNavigate();
  const triggersQ = useTriggers();
  const templatesQ = useTemplates();
  const topicsQ = useTopics();
  const update = useUpdateTrigger();
  const [draft, setDraft] = useState("");
  const search = useRef<HTMLInputElement>(null);
  const [dialog, setDialog] = useState<Trigger | "new" | null>(null);
  const [deleting, setDeleting] = useState<Trigger | null>(null);

  const rows = useMemo(() => triggersQ.data?.data ?? [], [triggersQ.data]);
  const shown = rows.filter((x) => draft === "" || x.name.toLowerCase().includes(draft.toLowerCase()) || x.event_name.toLowerCase().includes(draft.toLowerCase()));
  const templates = templatesQ.data?.data ?? [];
  const topics = topicsQ.data?.data ?? [];
  const [sel, setSel] = useListKeys(shown.length, (i) => {
    const trig = shown[i];
    if (trig) void navigate(`/p/${project}/triggers/${trig.id}`);
  }, search);

  const toggle = async (trig: Trigger) => {
    try {
      const updated = await update.mutateAsync({ id: trig.id, body: { enabled: !trig.enabled } });
      toast.success(updated.enabled ? t("Trigger enabled") : t("Trigger disabled"), { description: updated.name });
    } catch (err) {
      toast.error(t("Could not change the trigger"), { description: errorText(err) });
    }
  };

  if (triggersQ.isError) return <ErrorState error={triggersQ.error} retry={() => void triggersQ.refetch()} />;
  if (templatesQ.isError) return <ErrorState error={templatesQ.error} retry={() => void templatesQ.refetch()} />;
  if (!triggersQ.data || !templatesQ.data || !topicsQ.data) return <Loading rows={4} />;

  return (
    <>
      <PageHead
        title={t("Triggers")}
        sub={t("When an app event arrives, herald sends one template to that contact. Firings are listed on each trigger.")}
        actions={
          <>
            <CurlButton path="/v1/triggers" />
            <Button onClick={() => setDialog("new")} data-testid="open-create-trigger">
              <Plus />{t("New trigger")}
            </Button>
          </>
        }
      />
      <div className="filterbar">
        <form className="input search" role="search" onSubmit={(e: FormEvent) => e.preventDefault()}>
          <Search size={18} className="text-fg-subtle" />
          <input
            ref={search}
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            placeholder={t("Filter by name or event")}
            aria-label={t("Filter triggers")}
            className="h-full min-w-0 flex-1 bg-transparent outline-none placeholder:text-fg-subtle"
            data-testid="trigger-search"
          />
        </form>
      </div>
      {shown.length === 0 ? (
        <Empty title={rows.length === 0 ? t("No triggers yet") : t("No triggers match")} action={rows.length === 0 ? <Button onClick={() => setDialog("new")}><Plus />{t("New trigger")}</Button> : undefined}>
          {rows.length === 0
            ? t("Report an event with POST /v1/events and this rule sends the template to that contact.")
            : t('Nothing matches "{draft}".', { draft })}
        </Empty>
      ) : (
        <section className="section" aria-labelledby="triggers-heading">
          <div className="section-head">
            <h2 id="triggers-heading">{t("Rules")}</h2>
            <span className="meta">{tn(shown.length, "{count} shown")}</span>
          </div>
          <table className="table table-stack" aria-label={t("Triggers")} data-testid="triggers-table">
            <colgroup>
              <col style={{ width: 110 }} />
              <col />
              <col style={{ width: 120 }} className="hide-sm" />
              <col style={{ width: 110 }} className="hide-sm" />
              <col style={{ width: 245 }} />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">{t("State")}</th>
                <th scope="col">{t("Rule")}</th>
                <th scope="col" data-sm="hide">{t("Delay")}</th>
                <th scope="col" data-sm="hide">{t("Topic")}</th>
                <th scope="col" className="num" data-sm="end">
                  <span className="sr-only">{t("Actions")}</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {shown.map((trig, i) => (
                <tr key={trig.id} aria-selected={i === sel} onClick={() => void navigate(`/p/${project}/triggers/${trig.id}`)} onMouseEnter={() => setSel(i)} data-testid="trigger-row">
                  <td>
                    <Status status={trig.enabled ? "enabled" : "disabled"} />
                  </td>
                  <td>
                    <div className="two">
                      <span>{trig.name}</span>
                      <span className="s">{triggerSummary(trig, templates)}</span>
                    </div>
                  </td>
                  <td data-sm="hide">{formatDelay(trig.delay_seconds)}</td>
                  <td className="subtle" data-sm="hide">{trig.topic_id ? topicName(topics, trig.topic_id) : t("Any")}</td>
                  <td className="num" data-sm="end">
                    <span className="inline-flex flex-wrap items-center justify-end gap-1">
                      <SwitchButton checked={trig.enabled} onToggle={() => void toggle(trig)} label={trig.enabled ? t("Disable {name}", { name: trig.name }) : t("Enable {name}", { name: trig.name })} testId={`trigger-toggle-${trig.id}`} />
                      <Button variant="secondary" size="sm" onClick={(e) => { e.stopPropagation(); setDialog(trig); }} data-testid={`edit-trigger-${trig.id}`}>
                        <Pencil />{t("Edit")}
                      </Button>
                      <Button variant="danger" size="sm" onClick={(e) => { e.stopPropagation(); setDeleting(trig); }} data-testid={`delete-trigger-${trig.id}`}>
                        <Trash2 />{t("Delete")}
                      </Button>
                    </span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          <div className="list-foot">
            <span>{t("{count} enabled · last change {when}", { count: formatNumber(rows.filter((x) => x.enabled).length), when: rows[0] ? formatRelative(rows[0].updated_at) : "—" })}</span>
          </div>
        </section>
      )}
      <TriggerDialog trigger={dialog} templates={templates} topics={topics} onClose={() => setDialog(null)} />
      <DeleteTriggerDialog trigger={deleting} onClose={() => setDeleting(null)} />
    </>
  );
}
