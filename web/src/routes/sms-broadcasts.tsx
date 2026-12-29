import { DateTimeField } from "@/components/ui/date-time-field";
import { Select } from "@/components/ui/select";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Plus, Send } from "lucide-react";
import { useState, type FormEvent } from "react";
import { toast } from "sonner";

import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { Meter } from "@/components/brand/devices";
import { Status } from "@/components/brand/marks";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { formatDateTime, formatNumber } from "@/lib/format";
import { t, tText, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";
import {
  cancelSmsBroadcast,
  createSmsBroadcast,
  deleteSmsBroadcast,
  getSmsBroadcast,
  listSmsBroadcasts,
  listSmsTemplates,
  measureSmsBody,
  sendSmsBroadcast,
  type SmsBroadcast,
} from "@/lib/sms";
import { SmsMeter, canAdminSms, canSendSms, errorText, senderName, useProjectRole, useSmsSenders } from "./sms-shared";

function parseVars(raw: string): [string, string][] {
  const out: [string, string][] = [];
  for (const part of raw.split(",")) {
    const [k, ...rest] = part.split("=");
    if (k && k.trim()) out.push([k.trim(), rest.join("=").trim()]);
  }
  return out;
}

function BroadcastStatus({ status }: { status: string }) {
  useLocale();
  const label = status === "draft" ? "Draft" : status === "scheduled" ? "Scheduled" : status === "sending" ? "Sending" : status === "canceled" ? "Cancelled" : status;
  return <Status status={status === "sending" ? "sending" : status === "scheduled" ? "scheduled" : status === "draft" ? "queued" : "canceled"}>{tText(label)}</Status>;
}

export default function SmsBroadcasts() {
  useLocale();
  const project = useProject();
  const role = useProjectRole();
  const canAdmin = canAdminSms(role);
  const canSend = canSendSms(role);
  const qc = useQueryClient();
  const broadcasts = useQuery({ queryKey: ["sms-broadcasts", project], queryFn: () => listSmsBroadcasts(project) });
  const templates = useQuery({ queryKey: ["sms-templates", project], queryFn: () => listSmsTemplates(project) });
  const senders = useSmsSenders();
  const [name, setName] = useState("");
  const [body, setBody] = useState("");
  const [templateId, setTemplateId] = useState("");
  const [variables, setVariables] = useState("");
  const [recipients, setRecipients] = useState("");
  const [senderId, setSenderId] = useState("");
  const [scheduledAt, setScheduledAt] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [detail, setDetail] = useState<SmsBroadcast | null>(null);
  const rows = broadcasts.data?.data ?? [];
  const templateRows = templates.data?.data ?? [];
  const senderRows = senders.data?.data ?? [];
  const parsedRecipients = recipients.split(/[\n,;]+/).map((s) => s.trim()).filter(Boolean);
  const selectedTemplate = templateRows.find((tpl) => tpl.id === templateId);
  const effectiveBody = selectedTemplate ? selectedTemplate.body : body;
  const bodyStats = measureSmsBody(effectiveBody);
  const totalSegments = parsedRecipients.length * Math.max(1, bodyStats.segments || (effectiveBody ? 1 : 0));

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setBusy(true);
    try {
      const tos = recipients.split(/[\n,;]+/).map((s) => s.trim()).filter(Boolean);
      const when = scheduledAt ? new Date(scheduledAt).toISOString() : undefined;
      const created = await createSmsBroadcast(project, {
        name: name.trim(),
        ...(templateId ? { template_id: templateId, variables: Object.fromEntries(parseVars(variables)) } : { body }),
        ...(senderId ? { sender_id: senderId } : {}),
        ...(when ? { scheduled_at: when } : {}),
        recipients: tos,
      });
      toast.success(t("SMS broadcast created"));
      setDetail(created);
      setName("");
      setBody("");
      setTemplateId("");
      setVariables("");
      setRecipients("");
      setScheduledAt("");
      await qc.invalidateQueries({ queryKey: ["sms-broadcasts", project] });
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  const act = async (b: SmsBroadcast, action: "send" | "cancel" | "delete" | "view") => {
    setError(null);
    setBusy(true);
    try {
      if (action === "send") {
        setDetail(await sendSmsBroadcast(project, b.id));
        toast.success(t("SMS broadcast queued"));
      } else if (action === "cancel") {
        setDetail(await cancelSmsBroadcast(project, b.id));
        toast.success(t("SMS broadcast canceled"));
      } else if (action === "delete") {
        await deleteSmsBroadcast(project, b.id);
        setDetail(null);
        toast.success(t("SMS broadcast deleted"));
      } else {
        setDetail(await getSmsBroadcast(project, b.id));
      }
      await qc.invalidateQueries({ queryKey: ["sms-broadcasts", project] });
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="grid gap-5">
      <PageHead
        title={t("SMS broadcasts")}
        sub={t("Send one message to a list of phone numbers. Suppressed and opted-out numbers are filtered before any carrier call.")}
        actions={
          <>
            <CurlButton path="/v1/sms/broadcasts" />
            {canAdmin ? (
              <Button onClick={() => setDetail(null)} data-testid="new-sms-broadcast">
                <Plus className="size-4" /> {t("New broadcast")}
              </Button>
            ) : undefined}
          </>
        }
      />
      {!canAdmin && <p className="text-sm text-fg-subtle">{t("Managing SMS broadcasts needs the sms:admin scope (admins and owners).")}</p>}
      {error && <p className="text-sm text-gules-text" role="alert" data-testid="sms-broadcast-error">{error}</p>}

      {canAdmin && (
        <form className="campaign-grid" onSubmit={(e) => void submit(e)} data-testid="sms-broadcast-form">
          <div className="card grid gap-4 p-5">
            <div className="grid gap-4 sm:grid-cols-2">
              <div className="field">
                <Label htmlFor="sms-broadcast-name">{t("Name")}</Label>
                <Input id="sms-broadcast-name" required value={name} onChange={(e) => setName(e.target.value)} placeholder="Service notice" data-testid="sms-broadcast-name" />
              </div>
              <div className="field">
                <Label htmlFor="sms-broadcast-sender">{t("Sender")}</Label>
                <Select id="sms-broadcast-sender" className="h-10 rounded-md border border-border bg-bg px-3 text-sm" value={senderId} onChange={(e) => setSenderId(e.target.value)} data-testid="sms-broadcast-sender">
                  <option value="">{t("Automatic")}</option>
                  {senderRows.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
                </Select>
              </div>
            </div>
            <div className="field">
              <Label htmlFor="sms-broadcast-template">{t("Template")}</Label>
              <Select id="sms-broadcast-template" className="h-10 rounded-md border border-border bg-bg px-3 text-sm" value={templateId} onChange={(e) => setTemplateId(e.target.value)} data-testid="sms-broadcast-template">
                <option value="">{t("No template (write body)")}</option>
                {templateRows.map((tpl) => <option key={tpl.id} value={tpl.id}>{tpl.name}</option>)}
              </Select>
            </div>
            {templateId ? (
              <div className="field">
                <Label htmlFor="sms-broadcast-vars">{t("Variables: code=42, name=Ada")}</Label>
                <Input id="sms-broadcast-vars" value={variables} onChange={(e) => setVariables(e.target.value)} data-testid="sms-broadcast-vars" />
              </div>
            ) : (
              <div className="field">
                <Label htmlFor="sms-broadcast-body">{t("Body")}</Label>
                <Textarea id="sms-broadcast-body" required value={body} onChange={(e) => setBody(e.target.value)} data-testid="sms-broadcast-body" />
              </div>
            )}
            <SmsMeter body={effectiveBody} />
            <div className="field">
              <Label htmlFor="sms-broadcast-recipients">{t("Recipients (one E.164 number per line)")}</Label>
              <Textarea id="sms-broadcast-recipients" required value={recipients} onChange={(e) => setRecipients(e.target.value)} placeholder={"+14155550132\n+420777000111"} data-testid="sms-broadcast-recipients" />
            </div>
            <div className="field">
              <Label htmlFor="sms-broadcast-schedule">{t("Schedule (optional)")}</Label>
              <DateTimeField id="sms-broadcast-schedule" value={scheduledAt} onChange={(e) => setScheduledAt(e.target.value)} data-testid="sms-broadcast-schedule" />
            </div>
          </div>

          <aside className="ticket" aria-label={t("Dispatch ticket")}>
            <p className="ticket-k">{t("Dispatch ticket")}</p>
            <div className="ticket-n">
              <b>{formatNumber(parsedRecipients.length)}</b>
              <span>{t("recipients queued")}</span>
            </div>
            <dl>
              <div><dt>{t("Segments per SMS")}</dt><dd className="tabular">{formatNumber(bodyStats.segments)}</dd></div>
              <div><dt>{t("Est. total segments")}</dt><dd className="tabular">{formatNumber(parsedRecipients.length > 0 ? totalSegments : 0)}</dd></div>
              <div><dt>{t("Sender")}</dt><dd>{senderName(senderRows, senderId || null)}</dd></div>
              <div><dt>{t("Starts")}</dt><dd>{scheduledAt ? formatDateTime(new Date(scheduledAt).toISOString()) : t("When you send it")}</dd></div>
            </dl>
            <Button type="submit" disabled={busy} data-testid="create-sms-broadcast">{t("Create broadcast")}</Button>
          </aside>
        </form>
      )}

      {broadcasts.isError ? (
        <ErrorState error={broadcasts.error} retry={() => void broadcasts.refetch()} />
      ) : broadcasts.isPending ? (
        <Loading rows={4} />
      ) : rows.length === 0 ? (
        <Empty title={t("No SMS broadcasts yet")}>{t("Create a broadcast to queue one message to many numbers.")}</Empty>
      ) : (
        <div className="card card-flush overflow-x-auto">
          <table className="table" aria-label={t("SMS broadcasts")} data-testid="sms-broadcasts-table">
            <thead>
              <tr>
                <th scope="col">{t("Status")}</th>
                <th scope="col">{t("Name")}</th>
                <th scope="col">{t("Distribution")}</th>
                <th scope="col" className="num">{t("Recipients")}</th>
                <th scope="col">{t("Scheduled")}</th>
                <th scope="col"><span className="sr-only">{t("Actions")}</span></th>
              </tr>
            </thead>
            <tbody>
              {rows.map((b) => (
                <tr key={b.id} data-testid="sms-broadcast-row">
                  <td><BroadcastStatus status={b.status} /></td>
                  <td>{b.name}</td>
                  <td>
                    <div className="row-meter">
                      <Meter
                        label={`${t("Queued")} ${b.counts.queued}, ${t("Suppressed")} ${b.counts.suppressed}`}
                        parts={[
                          { key: "q", label: "Queued", value: b.counts.queued, tincture: "vert" },
                          { key: "s", label: "Suppressed", value: b.counts.suppressed, tincture: "argent" },
                          { key: "f", label: "Failed", value: b.counts.failed, tincture: "gules" },
                        ]}
                      />
                      <span>{t("{queued} queued, {suppressed} suppressed", { queued: formatNumber(b.counts.queued), suppressed: formatNumber(b.counts.suppressed) })}</span>
                    </div>
                  </td>
                  <td className="num">{b.counts.total}</td>
                  <td>{b.scheduled_at ? formatDateTime(b.scheduled_at) : "-"}</td>
                  <td>
                    <span className="acts">
                      <Button type="button" variant="ghost" size="sm" onClick={() => void act(b, "view")}>{t("View")}</Button>
                      {canSend && (b.status === "draft" || b.status === "scheduled") && (
                        <Button type="button" variant="ghost" size="sm" disabled={busy} onClick={() => void act(b, "send")}><Send className="size-3" /> {t("Send")}</Button>
                      )}
                      {canAdmin && (b.status === "draft" || b.status === "scheduled") && (
                        <Button type="button" variant="ghost" size="sm" disabled={busy} onClick={() => void act(b, "cancel")}>{t("Cancel")}</Button>
                      )}
                      {canAdmin && b.status !== "sending" && (
                        <Button type="button" variant="ghost" size="sm" disabled={busy} onClick={() => void act(b, "delete")}>{t("Delete")}</Button>
                      )}
                    </span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {detail && (
        <div className="card p-5" data-testid="sms-broadcast-detail">
          <div className="mb-2 flex items-center justify-between">
            <h2 className="text-md font-semibold">{detail.name}</h2>
            <Button type="button" variant="ghost" size="sm" onClick={() => setDetail(null)}>{t("Close")}</Button>
          </div>
          <p className="text-sm text-fg-muted" data-testid="sms-broadcast-detail-body">{detail.body}</p>
          <div className="mt-3 flex flex-wrap gap-2 text-xs text-fg-subtle">
            <span>{t("Total")}: {detail.counts.total}</span>
            <span>{t("Queued")}: {detail.counts.queued}</span>
            <span>{t("Suppressed")}: {detail.counts.suppressed}</span>
          </div>
          {detail.recipients && detail.recipients.length > 0 && (
            <ul className="mt-3 grid gap-1 text-sm">
              {detail.recipients.map((r) => <li key={r.to} className="flex justify-between font-mono"><span>{r.to}</span><span>{r.status}</span></li>)}
            </ul>
          )}
        </div>
      )}
    </div>
  );
}
