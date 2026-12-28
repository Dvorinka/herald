import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Plus, Search } from "lucide-react";
import { useState, type FormEvent } from "react";
import { toast } from "sonner";

import { Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { formatDateTime } from "@/lib/format";
import { t, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";
import {
  createSmsTemplate,
  deleteSmsTemplate,
  listSmsTemplateVersions,
  listSmsTemplates,
  previewSmsTemplate,
  updateSmsTemplate,
  type SmsTemplate,
} from "@/lib/sms";
import { canAdminSms, errorText, useProjectRole } from "./sms-shared";

function parseVars(raw: string): [string, string][] {
  const out: [string, string][] = [];
  for (const part of raw.split(",")) {
    const [k, ...rest] = part.split("=");
    if (k && k.trim()) out.push([k.trim(), rest.join("=").trim()]);
  }
  return out;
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
  const [versions, setVersions] = useState<{ version: number; body: string }[] | null>(null);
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
      setVersions(out.data);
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

  return (
    <div className="grid gap-5">
      <PageHead
        title={t("SMS templates")}
        sub={t("Versioned SMS bodies with {{variables}} rendered at send time.")}
        actions={
          canAdmin ? (
            <Button onClick={() => startEdit(null)} data-testid="new-sms-template">
              <Plus className="size-4" /> {t("New template")}
            </Button>
          ) : undefined
        }
      />
      {!canAdmin && <p className="text-sm text-fg-subtle">{t("Managing SMS templates needs the sms:admin scope (admins and owners).")}</p>}
      {error && <p className="text-sm text-gules-text" data-testid="sms-template-error">{error}</p>}

      {canAdmin && (
        <form className="card grid gap-4 p-5" onSubmit={(e) => void save(e)} data-testid="sms-template-form">
          <div className="field">
            <Label htmlFor="sms-template-name">{t("Template name")}</Label>
            <Input id="sms-template-name" required value={name} onChange={(e) => setName(e.target.value)} data-testid="sms-template-name" />
          </div>
          <div className="field">
            <Label htmlFor="sms-template-body">{t("Body")}</Label>
            <Textarea id="sms-template-body" required value={body} onChange={(e) => setBody(e.target.value)} placeholder={t("Hello {{name}}, your code is {{code}}")} data-testid="sms-template-body" />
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
          {preview !== null && (
            <div className="rounded-lg border border-border bg-bg-sunken p-3 text-sm" data-testid="sms-template-preview">
              <div className="text-xs text-fg-subtle">{t("Preview result")}</div>
              <div className="mt-1 whitespace-pre-wrap">{preview}</div>
            </div>
          )}
        </form>
      )}

      {templates.isError ? (
        <ErrorState error={templates.error} retry={() => void templates.refetch()} />
      ) : templates.isPending ? (
        <Loading rows={4} />
      ) : templatesRows.length === 0 ? (
        <Empty title={t("No SMS templates yet")}>{t("Create a template with {{variables}} to reuse across sends and broadcasts.")}</Empty>
      ) : (
        <div className="card card-flush overflow-hidden">
          <table className="table" aria-label={t("SMS templates")} data-testid="sms-templates-table">
            <thead>
              <tr><th>{t("Name")}</th><th>{t("Version")}</th><th>{t("Body")}</th><th>{t("Updated")}</th><th /></tr>
            </thead>
            <tbody>
              {templatesRows.map((tpl) => (
                <tr key={tpl.id} data-testid="sms-template-row">
                  <td>{tpl.name}</td>
                  <td className="num">v{tpl.version}</td>
                  <td className="font-mono text-xs">{tpl.body}</td>
                  <td>{formatDateTime(tpl.updated_at)}</td>
                  <td className="flex gap-1">
                    {canAdmin && <Button type="button" variant="ghost" size="sm" onClick={() => startEdit(tpl)}>{t("Edit")}</Button>}
                    <Button type="button" variant="ghost" size="sm" onClick={() => void loadVersions(tpl)}>{t("Versions")}</Button>
                    {canAdmin && <Button type="button" variant="ghost" size="sm" onClick={() => void remove(tpl)}>{t("Delete")}</Button>}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {versions && (
        <div className="card p-5" data-testid="sms-template-versions">
          <div className="mb-2 flex items-center justify-between">
            <h2 className="text-md font-semibold">{t("Versions")}</h2>
            <Button type="button" variant="ghost" size="sm" onClick={() => setVersions(null)}>{t("Close")}</Button>
          </div>
          <ul className="grid gap-2 text-sm">
            {versions.map((v) => <li key={v.version} className="rounded border border-border p-2"><span className="mono">v{v.version}</span> {v.body}</li>)}
          </ul>
        </div>
      )}
    </div>
  );
}
