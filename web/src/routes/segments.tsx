import { Eye, Pencil, Plus, Search, Trash2, X } from "lucide-react";
import { Select } from "@/components/ui/select";
import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { useNavigate, useSearchParams } from "react-router";
import { toast } from "sonner";

import type { Schemas } from "@/api/client";
import { useCreateSegment, useCreateTopic, useDeleteSegment, useDeleteTopic, useSegmentPreview, useSegments, useTopics, useUpdateSegment, useUpdateTopic } from "@/api/queries/audience";
import { CopyButton } from "@/components/brand/copy-button";
import { Arms } from "@/components/brand/marks";
import { CapCells } from "@/components/brand/devices";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg, Tabs, errorText, useListKeys } from "@/components/common";
import { Picker, topicOptions } from "@/components/pickers";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { definitionToRows, emptyRows, rowsToDefinition, summarizeDefinition, type PropertyRow, type SegmentRows } from "@/lib/audience";
import { formatNumber, formatRelative } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";

type Topic = Schemas["Topic"];
type Segment = Schemas["Segment"];

function useDebounced<T>(value: T, ms: number): T {
  const [debounced, setDebounced] = useState(value);
  useEffect(() => {
    const timer = setTimeout(() => setDebounced(value), ms);
    return () => clearTimeout(timer);
  }, [value, ms]);
  return debounced;
}

function TopicDialog({ topic, onClose }: { topic: Topic | "new" | null; onClose: () => void }) {
  useLocale();
  const create = useCreateTopic();
  const update = useUpdateTopic();
  const [name, setName] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [seen, setSeen] = useState(topic);
  if (seen !== topic) {
    setSeen(topic);
    setName(topic && topic !== "new" ? topic.name : "");
    setError(null);
  }
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    try {
      if (topic === "new") {
        const created = await create.mutateAsync(name.trim());
        toast.success(t("Topic created"), { description: created.name });
      } else if (topic) {
        const updated = await update.mutateAsync({ id: topic.id, name: name.trim() });
        toast.success(t("Topic renamed"), { description: updated.name });
      }
      onClose();
    } catch (err) {
      setError(errorText(err));
    }
  };
  return (
    <Dialog open={topic !== null} onOpenChange={(open) => { if (!open) onClose(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="topic-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{topic === "new" ? t("New topic") : t("Rename topic")}</DialogTitle>
          <DialogDescription>{t("Topics carry per-topic consent. Names are unique in this project.")}</DialogDescription>
        </DialogHeader>
        <form id="topic-form" className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <div className="field">
            <Label htmlFor="topic-name">{t("Name")}</Label>
            <Input id="topic-name" required value={name} onChange={(e) => setName(e.target.value)} placeholder="Product news" data-testid="topic-name" />
          </div>
          {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        </form>
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={onClose}>{t("Cancel")}</Button>
          <Button type="submit" form="topic-form" disabled={name.trim() === "" || create.isPending || update.isPending} data-testid="topic-submit">
            {topic === "new" ? t("Create topic") : t("Rename topic")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function DeleteTopicDialog({ topic, onClose }: { topic: Topic | null; onClose: () => void }) {
  useLocale();
  const remove = useDeleteTopic();
  const [error, setError] = useState<string | null>(null);
  const submit = async () => {
    if (!topic) return;
    setError(null);
    try {
      await remove.mutateAsync(topic.id);
      toast.success(t("Topic deleted"), { description: topic.name });
      onClose();
    } catch (err) {
      setError(errorText(err));
    }
  };
  return (
    <Dialog open={topic !== null} onOpenChange={(open) => { if (!open) onClose(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="delete-topic-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Delete {name}", { name: topic?.name ?? t("topic") })}</DialogTitle>
          <DialogDescription>{t("Deleting a topic removes its subscription rows. Contacts themselves are kept.")}</DialogDescription>
        </DialogHeader>
        {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={onClose}>{t("Cancel")}</Button>
          <Button variant="danger" onClick={() => void submit()} disabled={remove.isPending} data-testid="confirm-delete-topic">
            {remove.isPending ? t("Deleting") : t("Delete topic")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function PropertyRowFields({ row, index, onChange, onRemove }: { row: PropertyRow; index: number; onChange: (row: PropertyRow) => void; onRemove: () => void }) {
  useLocale();
  return (
    <div className="flex flex-wrap items-end gap-2" data-testid={`segment-property-${index}`}>
      <div className="field min-w-28 flex-1">
        <Label htmlFor={`prop-key-${index}`}>{t("Property")}</Label>
        <Input id={`prop-key-${index}`} value={row.key} onChange={(e) => onChange({ ...row, key: e.target.value })} placeholder="plan" data-testid={`segment-property-key-${index}`} />
      </div>
      <div className="field min-w-32 flex-1">
        <Label htmlFor={`prop-op-${index}`}>{t("Condition")}</Label>
        <Select id={`prop-op-${index}`} className="select w-full" value={row.op} onChange={(e) => onChange({ ...row, op: e.target.value === "exists" || e.target.value === "not-exists" ? e.target.value : "equals" })} data-testid={`segment-property-op-${index}`}>
          <option value="equals">{t("equals")}</option>
          <option value="exists">{t("exists")}</option>
          <option value="not-exists">{t("does not exist")}</option>
        </Select>
      </div>
      {row.op === "equals" && (
        <div className="field min-w-28 flex-1">
          <Label htmlFor={`prop-value-${index}`}>{t("Value")}</Label>
          <Input id={`prop-value-${index}`} value={row.value} onChange={(e) => onChange({ ...row, value: e.target.value })} placeholder="pro" data-testid={`segment-property-value-${index}`} />
        </div>
      )}
      <Button variant="ghost" size="icon" aria-label={t("Remove property condition {index}", { index: index + 1 })} onClick={onRemove} data-testid={`segment-property-remove-${index}`}>
        <X />
      </Button>
    </div>
  );
}

function SegmentDialog({ segment, topics, onClose }: { segment: Segment | "new" | null; topics: Topic[]; onClose: () => void }) {
  useLocale();
  const create = useCreateSegment();
  const update = useUpdateSegment();
  const [name, setName] = useState("");
  const [rows, setRows] = useState<SegmentRows>(emptyRows);
  const [error, setError] = useState<string | null>(null);
  const [seen, setSeen] = useState(segment);
  if (seen !== segment) {
    setSeen(segment);
    setName(segment && segment !== "new" ? segment.name : "");
    setRows(segment && segment !== "new" ? definitionToRows(segment.definition) : emptyRows());
    setError(null);
  }
  const definition = useMemo(() => rowsToDefinition(rows), [rows]);
  const debounced = useDebounced(definition, 300);
  const preview = useSegmentPreview(debounced, segment !== null);
  const pending = create.isPending || update.isPending;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    try {
      if (segment === "new") {
        const created = await create.mutateAsync({ name: name.trim(), definition });
        toast.success(t("Segment created"), { description: t("{name}: {contacts}", { name: created.name, contacts: tn(created.contact_count, "{count} contact matches") }) });
      } else if (segment) {
        const updated = await update.mutateAsync({ id: segment.id, body: { name: name.trim(), definition } });
        toast.success(t("Segment saved"), { description: t("{name}: {contacts}", { name: updated.name, contacts: tn(updated.contact_count, "{count} contact matches") }) });
      }
      onClose();
    } catch (err) {
      setError(errorText(err));
    }
  };

  return (
    <Dialog open={segment !== null} onOpenChange={(open) => { if (!open) onClose(); }}>
      <DialogContent className="max-h-[calc(100vh-2rem)] gap-5 overflow-y-auto rounded-[20px] p-6 sm:max-w-xl" data-testid="segment-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{segment === "new" ? t("New segment") : t("Edit segment")}</DialogTitle>
          <DialogDescription>{t("All conditions must hold. The count previews live against the project contacts.")}</DialogDescription>
        </DialogHeader>
        <form id="segment-form" className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <div className="field">
            <Label htmlFor="segment-name">{t("Name")}</Label>
            <Input id="segment-name" required value={name} onChange={(e) => setName(e.target.value)} placeholder="Pro plan customers" data-testid="segment-name" />
          </div>
          <div className="field">
            <Label htmlFor="segment-email-contains">
              {t("Email contains")} <span className="text-fg-subtle">{t("optional")}</span>
            </Label>
            <Input id="segment-email-contains" value={rows.emailContains} onChange={(e) => setRows({ ...rows, emailContains: e.target.value })} placeholder="example.com" data-testid="segment-email-contains" />
          </div>
          <div className="grid gap-3">
            <span className="field-label">{t("Property conditions")}</span>
            {rows.properties.map((row, i) => (
              <PropertyRowFields
                key={i}
                row={row}
                index={i}
                onChange={(next) => setRows({ ...rows, properties: rows.properties.map((r, j) => (j === i ? next : r)) })}
                onRemove={() => setRows({ ...rows, properties: rows.properties.filter((_, j) => j !== i) })}
              />
            ))}
            <div>
              <Button variant="secondary" size="sm" onClick={() => setRows({ ...rows, properties: [...rows.properties, { key: "", op: "equals", value: "" }] })} data-testid="segment-add-property">
                <Plus />{t("Add property condition")}
              </Button>
            </div>
            <p className="field-help">{t("Values true, false and numbers match as JSON; anything else matches as text.")}</p>
          </div>
          <div className="field">
            <Label htmlFor="segment-topic">{t("Topic subscription")}</Label>
            <Picker id="segment-topic" value={rows.topicId} onChange={(v) => setRows({ ...rows, topicId: v })} options={topicOptions(topics)} noneLabel={t("Any topic state")} testId="segment-topic" />
          </div>
          {rows.topicId !== "" && (
            <div className="field">
              <span className="field-label">{t("Subscription status")}</span>
              <Seg
                label={t("Topic status")}
                value={rows.topicStatus}
                onChange={(v) => setRows({ ...rows, topicStatus: v })}
                options={[
                  { value: "subscribed", label: t("Subscribed") },
                  { value: "unsubscribed", label: t("Unsubscribed") },
                ]}
              />
              <p className="field-help">{t("Unsubscribed matches only contacts with an explicit unsubscribe row.")}</p>
            </div>
          )}
          <div className="field">
            <Label htmlFor="segment-event-type">
              {t("Has event")} <span className="text-fg-subtle">{t("optional")}</span>
            </Label>
            <Input id="segment-event-type" value={rows.eventType} onChange={(e) => setRows({ ...rows, eventType: e.target.value })} placeholder="email.opened" data-testid="segment-event-type" />
            <p className="field-help">{t("The contact has this event directly, or on an email sent to them. Bot-flagged opens and clicks do not count.")}</p>
          </div>
          {rows.eventType.trim() !== "" && (
            <div className="field">
              <Label htmlFor="segment-event-within-days">
                {t("Within days")} <span className="text-fg-subtle">{t("optional")}</span>
              </Label>
              <Input id="segment-event-within-days" inputMode="numeric" value={rows.eventWithinDays} onChange={(e) => setRows({ ...rows, eventWithinDays: e.target.value })} placeholder="30" data-testid="segment-event-within-days" />
            </div>
          )}
          <div className="rounded-md border border-border bg-bg-sunken p-3" data-testid="segment-preview" role="status">
            {preview.isFetching && !preview.data ? (
              <p className="text-sm text-fg-muted">{t("Counting matches…")}</p>
            ) : preview.isError ? (
              <p className="text-sm text-gules-text">{errorText(preview.error)}</p>
            ) : (
              <>
                <p className="text-sm">
                  <b data-testid="segment-preview-count">{formatNumber(preview.data?.count ?? 0)}</b> {tn(preview.data?.count ?? 0, "contact matches")}
                </p>
                {(preview.data?.contacts.length ?? 0) > 0 && (
                  <p className="mt-1 truncate text-sm text-fg-muted" data-testid="segment-preview-sample">
                    {preview.data?.contacts.slice(0, 5).map((c) => c.email_address).join(", ")}
                  </p>
                )}
              </>
            )}
          </div>
          {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        </form>
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={onClose}>{t("Cancel")}</Button>
          <Button type="submit" form="segment-form" disabled={name.trim() === "" || pending} data-testid="segment-submit">
            {segment === "new" ? t("Create segment") : t("Save segment")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function DeleteSegmentDialog({ segment, onClose }: { segment: Segment | null; onClose: () => void }) {
  useLocale();
  const remove = useDeleteSegment();
  const [error, setError] = useState<string | null>(null);
  const submit = async () => {
    if (!segment) return;
    setError(null);
    try {
      await remove.mutateAsync(segment.id);
      toast.success(t("Segment deleted"), { description: segment.name });
      onClose();
    } catch (err) {
      setError(errorText(err));
    }
  };
  return (
    <Dialog open={segment !== null} onOpenChange={(open) => { if (!open) onClose(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="delete-segment-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Delete {name}", { name: segment?.name ?? t("segment") })}</DialogTitle>
          <DialogDescription>{t("Contacts are kept. Broadcasts that used this segment no longer resolve it.")}</DialogDescription>
        </DialogHeader>
        {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={onClose}>{t("Cancel")}</Button>
          <Button variant="danger" onClick={() => void submit()} disabled={remove.isPending} data-testid="confirm-delete-segment">
            {remove.isPending ? t("Deleting") : t("Delete segment")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export default function Segments() {
  useLocale();
  const project = useProject();
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const tab = params.get("tab") === "topics" ? "topics" : "segments";
  const [draft, setDraft] = useState("");
  const search = useRef<HTMLInputElement>(null);

  const topicsQ = useTopics();
  const segmentsQ = useSegments();
  const topics = useMemo(() => topicsQ.data?.data ?? [], [topicsQ.data]);
  const segments = useMemo(() => segmentsQ.data?.data ?? [], [segmentsQ.data]);
  const topicNameOf = (id: string) => topics.find((x) => x.id === id)?.name ?? id;

  const [topicDialog, setTopicDialog] = useState<Topic | "new" | null>(null);
  const [deletingTopic, setDeletingTopic] = useState<Topic | null>(null);
  const [segmentDialog, setSegmentDialog] = useState<Segment | "new" | null>(null);
  const [deletingSegment, setDeletingSegment] = useState<Segment | null>(null);

  const shownSegments = segments.filter((s) => draft === "" || s.name.toLowerCase().includes(draft.toLowerCase()));
  const shownTopics = topics.filter((x) => draft === "" || x.name.toLowerCase().includes(draft.toLowerCase()));
  const shown = tab === "topics" ? shownTopics : shownSegments;
  const [sel, setSel] = useListKeys(shown.length, (i) => {
    if (tab === "topics") {
      const topic = shownTopics[i];
      if (topic) setTopicDialog(topic);
    } else {
      const s = shownSegments[i];
      if (s) void navigate(`/p/${project}/segments/${s.id}`);
    }
  }, search);

  const setTab = (next: string) => {
    setDraft("");
    setSel(0);
    setParams(next === "topics" ? { tab: "topics" } : {}, { replace: true });
  };

  if (topicsQ.isError) return <ErrorState error={topicsQ.error} retry={() => void topicsQ.refetch()} />;
  if (segmentsQ.isError) return <ErrorState error={segmentsQ.error} retry={() => void segmentsQ.refetch()} />;
  if (!topicsQ.data || !segmentsQ.data) return <Loading rows={4} />;

  return (
    <>
      <PageHead
        title={t("Segments & topics")}
        sub={t("Who a broadcast goes to, and what they agreed to receive. Segment counts are live.")}
        actions={
          <>
            <CurlButton path={tab === "topics" ? "/v1/topics" : "/v1/segments"} />
            {tab === "topics" ? (
              <Button onClick={() => setTopicDialog("new")} data-testid="open-create-topic">
                <Plus />{t("New topic")}
              </Button>
            ) : (
              <Button onClick={() => setSegmentDialog("new")} data-testid="open-create-segment">
                <Plus />{t("New segment")}
              </Button>
            )}
          </>
        }
      />
      <Tabs
        label={t("Audience")}
        idPrefix="audience"
        value={tab}
        onChange={setTab}
        tabs={[
          { value: "segments", label: t("Segments"), count: segments.length },
          { value: "topics", label: t("Topics"), count: topics.length },
        ]}
      />
      <div className="filterbar">
        <form className="input search" role="search" onSubmit={(e: FormEvent) => e.preventDefault()}>
          <Search size={18} className="text-fg-subtle" />
          <input
            ref={search}
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            placeholder={tab === "topics" ? t("Filter topics by name") : t("Filter segments by name")}
            aria-label={tab === "topics" ? t("Filter topics") : t("Filter segments")}
            className="h-full min-w-0 flex-1 bg-transparent outline-none placeholder:text-fg-subtle"
            data-testid="audience-search"
          />
        </form>
      </div>

      <div role="tabpanel" id={`audience-panel-${tab}`} aria-labelledby={`audience-${tab}`}>
      {tab === "segments" ? (
        shownSegments.length === 0 ? (
          <Empty title={segments.length === 0 ? t("No segments yet") : t("No segments match")} action={segments.length === 0 ? <Button onClick={() => setSegmentDialog("new")}><Plus />{t("New segment")}</Button> : undefined}>
            {segments.length === 0
              ? t("A segment is a saved filter over contacts: email, properties and topic consent. Broadcasts target segments.")
              : t('Nothing matches "{draft}".', { draft })}
          </Empty>
        ) : (
          <section className="section" aria-labelledby="segments-heading">
            <div className="section-head">
              <h2 id="segments-heading">{t("Segments")}</h2>
              <span className="meta">{tn(shownSegments.length, "{count} shown")}</span>
            </div>
            <table className="table table-stack sm-sized" aria-label={t("Segments")} data-testid="segments-table">
              <colgroup>
                <col />
                <col style={{ width: 260 }} />
                <col style={{ width: 120 }} className="hide-sm" />
                <col style={{ width: 140 }} />
              </colgroup>
              <thead>
                <tr>
                  <th scope="col">{t("Name")}</th>
                  <th scope="col" className="num">{t("Contacts")}</th>
                  <th scope="col" data-sm="hide">{t("Updated")}</th>
                  <th scope="col" className="num" data-sm="end">
                    <span className="sr-only">{t("Actions")}</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {shownSegments.map((s, i) => (
                  <tr key={s.id} aria-selected={i === sel} onClick={() => void navigate(`/p/${project}/segments/${s.id}`)} onMouseEnter={() => setSel(i)} data-testid="segment-row">
                    <td>
                      <div className="who">
                        <Arms name={s.name} />
                        <div className="two">
                          <span>{s.name}</span>
                          <span className="s">{summarizeDefinition(s.definition, topicNameOf)}</span>
                        </div>
                      </div>
                    </td>
                    <td>
                      <span className="sized">
                        <CapCells used={s.contact_count} cap={Math.max(1, ...segments.map((x) => x.contact_count))} n={20} plain />
                        <b data-testid="segment-count">{formatNumber(s.contact_count)}</b>
                      </span>
                    </td>
                    <td className="subtle" data-sm="hide" title={s.updated_at}>{formatRelative(s.updated_at)}</td>
                    <td className="num" data-sm="end">
                      <span className="row-acts">
                        <Button variant="ghost" size="icon-sm" aria-label={t("View")} title={t("View")} onClick={(e) => { e.stopPropagation(); void navigate(`/p/${project}/segments/${s.id}`); }} data-testid={`view-segment-${s.id}`}><Eye /></Button>
                        <Button variant="ghost" size="icon-sm" aria-label={t("Edit")} title={t("Edit")} onClick={(e) => { e.stopPropagation(); setSegmentDialog(s); }} data-testid={`edit-segment-${s.id}`}><Pencil /></Button>
                        <Button variant="ghost" size="icon-sm" className="act-danger" aria-label={t("Delete")} title={t("Delete")} onClick={(e) => { e.stopPropagation(); setDeletingSegment(s); }} data-testid={`delete-segment-${s.id}`}><Trash2 /></Button>
                      </span>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </section>
        )
      ) : shownTopics.length === 0 ? (
        <Empty title={topics.length === 0 ? t("No topics yet") : t("No topics match")} action={topics.length === 0 ? <Button onClick={() => setTopicDialog("new")}><Plus />{t("New topic")}</Button> : undefined}>
          {topics.length === 0
            ? t("Topics are the consent choices people pick on the preference center, like Product news or Billing updates.")
            : t('Nothing matches "{draft}".', { draft })}
        </Empty>
      ) : (
        <section className="section" aria-labelledby="topics-heading">
          <div className="section-head">
            <h2 id="topics-heading">{t("Topics")}</h2>
            <span className="meta">{tn(shownTopics.length, "{count} shown")}</span>
          </div>
          <table className="table table-stack table-plain" aria-label={t("Topics")} data-testid="topics-table">
            <colgroup>
              <col />
              <col style={{ width: 120 }} className="hide-sm" />
              <col style={{ width: 170 }} />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">{t("Name")}</th>
                <th scope="col" data-sm="hide">{t("Created")}</th>
                <th scope="col" className="num" data-sm="end">
                  <span className="sr-only">{t("Actions")}</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {shownTopics.map((topic, i) => (
                <tr key={topic.id} aria-selected={i === sel} onMouseEnter={() => setSel(i)} data-testid="topic-row">
                  <td>
                    <div className="who">
                      <Arms name={topic.name} />
                      <div className="two">
                        <span>{topic.name}</span>
                        <span className="s inline-flex items-center gap-1 mono">{topic.id}<CopyButton value={topic.id} label={t("Copy topic id")} /></span>
                      </div>
                    </div>
                  </td>
                  <td className="subtle" data-sm="hide" title={topic.created_at}>{formatRelative(topic.created_at)}</td>
                  <td className="num" data-sm="end">
                    <span className="row-acts">
                      <Button variant="ghost" size="icon-sm" aria-label={t("Rename")} title={t("Rename")} onClick={() => setTopicDialog(topic)} data-testid={`rename-topic-${topic.id}`}><Pencil /></Button>
                      <Button variant="ghost" size="icon-sm" className="act-danger" aria-label={t("Delete")} title={t("Delete")} onClick={() => setDeletingTopic(topic)} data-testid={`delete-topic-${topic.id}`}><Trash2 /></Button>
                    </span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          <div className="list-foot">
            <span>{t("Deleting a topic removes its subscription rows; contacts are kept.")}</span>
          </div>
        </section>
      )}
      </div>

      <TopicDialog topic={topicDialog} onClose={() => setTopicDialog(null)} />
      <DeleteTopicDialog topic={deletingTopic} onClose={() => setDeletingTopic(null)} />
      <SegmentDialog segment={segmentDialog} topics={topics} onClose={() => setSegmentDialog(null)} />
      <DeleteSegmentDialog segment={deletingSegment} onClose={() => setDeletingSegment(null)} />
    </>
  );
}
