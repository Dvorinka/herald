import { useQuery, useQueryClient } from "@tanstack/react-query";
import { History, MessageSquareText, Pencil, Plus, Search, Trash2 } from "lucide-react";
import { useState, type FormEvent, type ReactNode } from "react";
import { toast } from "sonner";

import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { UnitCard } from "@/components/unit-card";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { formatRelative } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";
import {
  createSmsTemplate,
  deleteSmsTemplate,
  listSmsTemplateVersions,
  listSmsTemplates,
  measureSmsBody,
  previewSmsTemplate,
  updateSmsTemplate,
  type SmsTemplate,
} from "@/lib/sms";
import { SmsMeter, canAdminSms, errorText, useProjectRole } from "./sms-shared";

function parseVars(raw: string): [string, string][] {
  const out: [string, string][] = [];
  for (const part of raw.split(",")) {
    const [k, ...rest] = part.split("=");
    if (k && k.trim()) out.push([k.trim(), rest.join("=").trim()]);
  }
  return out;
}

function renderBubble(text: string): ReactNode[] {
  const parts: ReactNode[] = [];
  const re = /(\{\{\s*[\w.]+\s*\}\})/g;
  let last = 0;
  let m: RegExpExecArray | null;
  while ((m = re.exec(text)) !== null) {
    if (m.index > last) parts.push(text.slice(last, m.index));
    parts.push(<span key={m.index} className="sms-bubble-token">{m[1]}</span>);
    last = m.index + m[0].length;
  }
  if (last < text.length) parts.push(text.slice(last));
  return parts;
}

export default function SmsTemplates() {
  useLocale();
  const project = useProject();
  const role = useProjectRole();
  const canAdmin = canAdminSms(role);
  const qc = useQueryClient();
  const templates = useQuery({ queryKey: ["sms-templates", project], queryFn: () => listSmsTemplates(project) });
  const [editing, setEditing] = useState<SmsTemplate | null>(null);
  const [name, setName] = useState("");
  const [body, setBody] = useState("");
  const [varsInput, setVarsInput] = useState("");
  const [preview, setPreview] = useState<string | null>(null);
  const [versions, setVersions] = useState<{ title: string; list: { version: number; body: string }[] } | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const templatesRows = templates.data?.data ?? [];

  const startEdit = (tpl: SmsTemplate | null) => {
    setEditing(tpl);
    setName(tpl?.name ?? "");
    setBody(tpl?.body ?? "");
    setPreview(null);
    setVersions(null);
    setError(null);
  };

  const save = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setBusy(true);
    try {
      if (editing) {
        await updateSmsTemplate(project, editing.id, { name: name.trim(), body });
        toast.success(t("SMS template saved"));
      } else {
        await createSmsTemplate(project, name.trim(), body);
        toast.success(t("SMS template created"));
      }
      startEdit(null);
      await qc.invalidateQueries({ queryKey: ["sms-templates", project] });
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  const runPreview = async () => {
    if (!editing) return;
    setError(null);
    setBusy(true);
    try {
      const out = await previewSmsTemplate(project, editing.id, Object.fromEntries(parseVars(varsInput)));
      setPreview(out.body);
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  const loadVersions = async (tpl: SmsTemplate) => {
    setError(null);
    try {
      const out = await listSmsTemplateVersions(project, tpl.id);
      setVersions({ title: tpl.name, list: out.data });
    } catch (err) {
      setError(errorText(err));
    }
  };

  const remove = async (tpl: SmsTemplate) => {
    setError(null);
    try {
      await deleteSmsTemplate(project, tpl.id);
      toast.success(t("SMS template deleted"));
      await qc.invalidateQueries({ queryKey: ["sms-templates", project] });
    } catch (err) {
      setError(errorText(err));
    }
  };

  const bubbleText = preview ?? body;

  return (
    <div className="grid gap-5">
      <PageHead
        title={t("SMS templates")}
        sub={t("Versioned SMS bodies rendered at send time so earlier messages stay reproducible.")}
        actions={
          <>
            <CurlButton path="/v1/sms/templates" />
            {canAdmin ? (
              <Button onClick={() => startEdit(null)} data-testid="new-sms-template">
                <Plus className="size-4" /> {t("New template")}
              </Button>
            ) : undefined}
          </>
        }
      />
      {!canAdmin && <p className="text-sm text-fg-subtle">{t("Managing SMS templates needs the sms:admin scope (admins and owners).")}</p>}
      {error && <p className="text-sm text-gules-text" role="alert" data-testid="sms-template-error">{error}</p>}

      {canAdmin && (
        <div className="campaign-grid">
          <form className="card grid gap-4 p-5" onSubmit={(e) => void save(e)} data-testid="sms-template-form">
            <div className="card-head">
              <h2>{editing ? t("Edit template") : t("Compose template")}</h2>
              {editing && <span className="pill">v{editing.version}</span>}
            </div>
            <div className="field">
              <Label htmlFor="sms-template-name">{t("Template name")}</Label>
              <Input id="sms-template-name" required value={name} onChange={(e) => setName(e.target.value)} placeholder="otp-login" data-testid="sms-template-name" />
            </div>
            <div className="field">
              <Label htmlFor="sms-template-body">{t("Body")}</Label>
              <Textarea id="sms-template-body" required rows={4} value={body} onChange={(e) => { setBody(e.target.value); setPreview(null); }} placeholder={t("Hello {{name}}, your code is {{code}}")} data-testid="sms-template-body" />
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Button type="submit" disabled={busy} data-testid="save-sms-template">{editing ? t("Save template") : t("Create template")}</Button>
              {editing && (
                <>
                  <Input className="w-56" value={varsInput} onChange={(e) => setVarsInput(e.target.value)} placeholder={t("Variables: code=42, name=Ada")} aria-label={t("Preview variables")} data-testid="sms-template-vars" />
                  <Button type="button" variant="secondary" disabled={busy} onClick={() => void runPreview()} data-testid="preview-sms-template">
                    <Search className="size-4" /> {t("Preview")}
                  </Button>
                  <Button type="button" variant="ghost" onClick={() => startEdit(null)}>{t("Cancel")}</Button>
                </>
              )}
            </div>
          </form>

          <aside className="card grid content-start gap-4 p-5" aria-label={t("Handset preview")}>
            <div className="card-head">
              <h2>{t("Handset preview")}</h2>
              <span className="meta">{preview !== null ? t("Rendered") : t("Draft")}</span>
            </div>
            <div className="sms-handset" data-testid={preview !== null ? "sms-template-preview" : undefined}>
              {bubbleText ? (
                <div className="sms-bubble">{preview !== null ? preview : renderBubble(bubbleText)}</div>
              ) : (
                <p className="sms-bubble-empty">{t("Type a message to preview how it lands on a phone.")}</p>
              )}
            </div>
            <SmsMeter body={bubbleText} />
          </aside>
        </div>
      )}

      {templates.isError ? (
        <ErrorState error={templates.error} retry={() => void templates.refetch()} />
      ) : templates.isPending ? (
        <Loading rows={4} />
      ) : templatesRows.length === 0 ? (
        <Empty title={t("No SMS templates yet")}>{t("Create a template with {{variables}} to reuse across sends and broadcasts.")}</Empty>
      ) : (
        <section className="section" aria-labelledby="sms-templates-heading">
          <div className="section-head">
            <h2 id="sms-templates-heading">{t("Saved templates")}</h2>
            <span className="meta">{tn(templatesRows.length, "{count} shown")}</span>
          </div>
          <ul className="units" aria-label={t("SMS templates")} data-testid="sms-templates-table">
            {templatesRows.map((tpl) => {
              const stats = measureSmsBody(tpl.body);
              return (
                <UnitCard
                  key={tpl.id}
                  testId="sms-template-row"
                  icon={<MessageSquareText />}
                  name={tpl.name}
                  kind={stats.encoding === "UCS-2" ? t("Unicode (UCS-2)") : "GSM-7"}
                  figure={tpl.body}
                  id={tpl.id}
                  state={<span className="pill">v{tpl.version}</span>}
                  facts={[
                    { k: t("Segments"), v: String(stats.segments) },
                    { k: t("Updated"), v: formatRelative(tpl.updated_at), title: tpl.updated_at },
                  ]}
                  acts={
                    <>
                      <span className="acts">
                        {canAdmin && <Button type="button" variant="secondary" size="sm" onClick={() => startEdit(tpl)}><Pencil />{t("Edit")}</Button>}
                        <Button type="button" variant="ghost" size="sm" onClick={() => void loadVersions(tpl)}><History />{t("Versions")}</Button>
                      </span>
                      {canAdmin && <Button type="button" variant="ghost" size="icon-sm" className="act-danger" aria-label={t("Delete")} onClick={() => void remove(tpl)}><Trash2 /></Button>}
                    </>
                  }
                >
                  {tpl.variables.length > 0 && (
                    <div className="flex flex-wrap gap-1.5">
                      {tpl.variables.map((v) => <span key={v} className="tag">{`{{${v}}}`}</span>)}
                    </div>
                  )}
                </UnitCard>
              );
            })}
          </ul>
        </section>
      )}
      {versions && (
        <section className="card p-5" data-testid="sms-template-versions">
          <div className="mb-3 flex items-center justify-between">
            <h2 className="text-md font-semibold">{t("Versions")}: {versions.title}</h2>
            <Button type="button" variant="ghost" size="sm" onClick={() => setVersions(null)}>{t("Close")}</Button>
          </div>
          <ul className="grid gap-2 text-sm">
            {versions.list.map((v) => (
              <li key={v.version} className="flex items-start gap-3 rounded-xl border border-border bg-bg-sunken p-3">
                <span className="pill shrink-0">v{v.version}</span>
                <span className="whitespace-pre-wrap font-mono text-xs">{v.body}</span>
              </li>
            ))}
          </ul>
        </section>
      )}
    </div>
  );
}
