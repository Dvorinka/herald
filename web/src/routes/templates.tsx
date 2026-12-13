import { Eye, Plus, Send, Trash2 } from "lucide-react";
import { useState, type FormEvent } from "react";
import { Link, Navigate, useNavigate, useParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import {
  useCreateTemplate,
  useDeleteTemplate,
  useDomains,
  useMe,
  usePreviewTemplate,
  useTemplate,
  useTemplateVersions,
  useTemplates,
  useTestSendTemplate,
  useUpdateTemplate,
} from "@/api/queries";
import { CopyButton } from "@/components/brand/copy-button";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { formatDateTime } from "@/lib/format";
import { useProject } from "@/lib/project";
import { diffTemplateVersions, type DiffLine } from "@/lib/template-diff";

type Template = Schemas["Template"];
type Rendered = Schemas["RenderedTemplate"];

const PLACEHOLDER = /\{\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\}\}|\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\}/g;

/** Placeholder names in first-use order, as the server lists them for a version. */
export function templateVariableNames(parts: readonly (string | null | undefined)[]): string[] {
  const out: string[] = [];
  for (const part of parts) {
    if (!part) continue;
    for (const m of part.matchAll(PLACEHOLDER)) {
      const name = m[1] ?? m[2] ?? "";
      if (!out.includes(name)) out.push(name);
    }
  }
  return out;
}

const errText = (err: unknown) => (err instanceof ApiError ? `${err.message} (${err.code})` : "The request failed.");
const filledVars = (values: Record<string, string>) => Object.fromEntries(Object.entries(values).filter(([, v]) => v !== ""));

function VarInputs({ names, values, onChange, idPrefix = "var-" }: { names: string[]; values: Record<string, string>; onChange: (name: string, value: string) => void; idPrefix?: string }) {
  if (names.length === 0) return <p className="text-sm text-fg-subtle">This version uses no variables.</p>;
  return (
    <div className="grid gap-4 sm:grid-cols-2">
      {names.map((name) => (
        <div className="field" key={name}>
          <Label htmlFor={`${idPrefix}${name}`} className="mono">{`{{${name}}}`}</Label>
          <Input id={`${idPrefix}${name}`} value={values[name] ?? ""} onChange={(e) => onChange(name, e.target.value)} placeholder={name} autoComplete="off" spellCheck={false} data-testid={`${idPrefix}${name}`} />
        </div>
      ))}
    </div>
  );
}

function Editor({ template }: { template: Template }) {
  const update = useUpdateTemplate();
  const [subject, setSubject] = useState(template.subject);
  const [html, setHtml] = useState(template.html ?? "");
  const [text, setText] = useState(template.text ?? "");
  const [error, setError] = useState<string | null>(null);
  const dirty = subject !== template.subject || html !== (template.html ?? "") || text !== (template.text ?? "");
  const draftVars = templateVariableNames([subject, html, text]);

  const save = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    try {
      const saved = await update.mutateAsync({ id: template.id, body: { subject, html, text } });
      toast.success(`Saved version ${saved.version}`, { description: "Earlier versions stay sendable by pinning template_version." });
    } catch (err) {
      setError(errText(err));
    }
  };

  return (
    <section className="card" aria-label="Edit template" data-testid="template-editor">
      <div className="card-head">
        <h2>Edit</h2>
        <span className="meta">Saving appends version {template.version + 1}; earlier versions never change.</span>
      </div>
      <form className="grid gap-4" onSubmit={(e) => void save(e)} id="template-editor-form">
        <div className="field">
          <Label htmlFor="tpl-subject">Subject</Label>
          <Input id="tpl-subject" required value={subject} onChange={(e) => setSubject(e.target.value)} data-testid="template-subject" />
        </div>
        <div className="field">
          <Label htmlFor="tpl-html">HTML</Label>
          <Textarea id="tpl-html" rows={9} value={html} onChange={(e) => setHtml(e.target.value)} placeholder="<!doctype html>…" spellCheck={false} className="font-mono text-[12.5px] leading-5" data-testid="template-html" />
          <span className="field-help">Leave empty to send no HTML part. {"{{name}}"} escapes in HTML, {"{{{name}}}"} inserts raw.</span>
        </div>
        <div className="field">
          <Label htmlFor="tpl-text">Plain text</Label>
          <Textarea id="tpl-text" rows={6} value={text} onChange={(e) => setText(e.target.value)} placeholder="Plain-text body…" spellCheck={false} className="font-mono text-[12.5px] leading-5" data-testid="template-text" />
        </div>
        <div className="field">
          <span className="field-label">Variables in this draft</span>
          {draftVars.length === 0 ? (
            <span className="text-sm text-fg-subtle">No {"{{variables}}"} in the subject or bodies.</span>
          ) : (
            <span className="flex flex-wrap gap-2">
              {draftVars.map((n) => (
                <span key={n} className="query-token">{`{{${n}}}`}</span>
              ))}
            </span>
          )}
        </div>
        {error && (
          <p className="text-sm text-gules-text" role="alert">
            {error}
          </p>
        )}
      </form>
      <div className="mt-5 flex items-center gap-3">
        <span className="text-sm text-fg-subtle">{dirty ? "Unsaved changes" : `Version ${template.version} is saved`}</span>
        <Button type="submit" form="template-editor-form" className="ml-auto" disabled={!dirty || update.isPending} data-testid="template-save">
          {update.isPending ? "Saving" : `Save as version ${template.version + 1}`}
        </Button>
      </div>
    </section>
  );
}

function CreateDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (o: boolean) => void }) {
  const project = useProject();
  const navigate = useNavigate();
  const create = useCreateTemplate();
  const [name, setName] = useState("");
  const [subject, setSubject] = useState("");
  const [html, setHtml] = useState("");
  const [text, setText] = useState("");
  const [error, setError] = useState<string | null>(null);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    try {
      const t = await create.mutateAsync({ name: name.trim(), subject, html: html || undefined, text: text || undefined });
      onOpenChange(false);
      toast.success(`Created ${t.name} at version 1`);
      void navigate(`/p/${project}/templates/${t.id}`);
    } catch (err) {
      setError(errText(err));
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="create-template">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">New template</DialogTitle>
          <DialogDescription>Stored subject and bodies with {"{{variables}}"}, sent by template_id. Saving again appends a version.</DialogDescription>
        </DialogHeader>
        <form className="grid max-h-[60vh] gap-4 overflow-auto pr-1" onSubmit={(e) => void submit(e)} id="create-template-form">
          <div className="field">
            <Label htmlFor="ct-name">Name</Label>
            <Input id="ct-name" required value={name} onChange={(e) => setName(e.target.value)} placeholder="invoice-ready" autoComplete="off" spellCheck={false} data-testid="create-name" />
            <span className="field-help">Unique in this project. It cannot change later; sends pin the id and version.</span>
          </div>
          <div className="field">
            <Label htmlFor="ct-subject">Subject</Label>
            <Input id="ct-subject" required value={subject} onChange={(e) => setSubject(e.target.value)} data-testid="create-subject" />
          </div>
          <div className="field">
            <Label htmlFor="ct-html">HTML</Label>
            <Textarea id="ct-html" rows={6} value={html} onChange={(e) => setHtml(e.target.value)} spellCheck={false} className="font-mono text-[12.5px] leading-5" data-testid="create-html" />
          </div>
          <div className="field">
            <Label htmlFor="ct-text">Plain text</Label>
            <Textarea id="ct-text" rows={5} value={text} onChange={(e) => setText(e.target.value)} spellCheck={false} className="font-mono text-[12.5px] leading-5" data-testid="create-text" />
          </div>
          <span className="field-help">At least one of HTML or plain text is required.</span>
          {error && (
            <p className="text-sm text-gules-text" role="alert">
              {error}
            </p>
          )}
        </form>
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={() => onOpenChange(false)}>
            Cancel
          </Button>
          <Button type="submit" form="create-template-form" disabled={create.isPending} data-testid="create-submit">
            {create.isPending ? "Creating" : "Create template"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function TestSendDialog({
  open,
  onOpenChange,
  templateId,
  version,
  varNames,
  values,
  onVarChange,
}: {
  open: boolean;
  onOpenChange: (o: boolean) => void;
  templateId: string;
  version: number;
  varNames: string[];
  values: Record<string, string>;
  onVarChange: (name: string, value: string) => void;
}) {
  const project = useProject();
  const navigate = useNavigate();
  const me = useMe();
  const domains = useDomains();
  const send = useTestSendTemplate();
  const verified = domains.data?.data.filter((d) => d.sending && d.status === "verified") ?? [];
  const sending = domains.data?.data.filter((d) => d.sending) ?? [];
  const defaultFrom = verified[0] ? `herald@${verified[0].name}` : sending[0] ? `herald@${sending[0].name}` : "";
  const [to, setTo] = useState("");
  const [from, setFrom] = useState("");
  const [error, setError] = useState<string | null>(null);
  const defaultTo = me.data?.user.email ?? "";

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    try {
      const vars = filledVars(values);
      const res = await send.mutateAsync({
        id: templateId,
        body: {
          from: from || defaultFrom,
          to: [(to || defaultTo).trim()],
          version,
          ...(Object.keys(vars).length > 0 ? { variables: vars } : {}),
        },
      });
      onOpenChange(false);
      toast.success("Test email queued", {
        description: res.id,
        action: { label: "Open", onClick: () => void navigate(`/p/${project}/emails/${res.id}`) },
      });
    } catch (err) {
      setError(errText(err));
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="template-test-send">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">Send test email</DialogTitle>
          <DialogDescription>
            Renders version {version} and queues a real email through the normal send path, suppression checks included.
          </DialogDescription>
        </DialogHeader>
        {sending.length === 0 && domains.isSuccess ? (
          <p className="text-fg-muted">
            herald can only send from a sending domain.{" "}
            <Link className="link" to={`/p/${project}/setup`} onClick={() => onOpenChange(false)}>
              Add one
            </Link>
            .
          </p>
        ) : (
          <form className="grid gap-4" onSubmit={(e) => void submit(e)} id="template-test-form">
            <div className="field">
              <Label htmlFor="tt-to">To</Label>
              <Input id="tt-to" type="email" required value={to || defaultTo} onChange={(e) => setTo(e.target.value)} data-testid="test-send-to" />
            </div>
            <div className="field">
              <Label htmlFor="tt-from">From</Label>
              <Input id="tt-from" required value={from || defaultFrom} onChange={(e) => setFrom(e.target.value)} />
            </div>
            {varNames.length > 0 && <VarInputs names={varNames} values={values} onChange={onVarChange} idPrefix="test-var-" />}
            {error && (
              <p className="text-sm text-gules-text" role="alert">
                {error}
              </p>
            )}
          </form>
        )}
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={() => onOpenChange(false)}>
            Cancel
          </Button>
          <Button type="submit" form="template-test-form" disabled={send.isPending || sending.length === 0} data-testid="test-send-submit">
            {send.isPending ? "Sending" : "Send test email"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

type TemplateVersion = Schemas["TemplateVersion"];

function DiffPart({ title, lines }: { title: string; lines: DiffLine[] }) {
  if (lines.length === 0) return null;
  const changed = lines.some((l) => l.kind !== "same");
  return (
    <div>
      <h3 className="text-sm font-medium">
        {title} {changed ? <span className="subtle">(changed)</span> : <span className="subtle">(unchanged)</span>}
      </h3>
      <div className="code mt-2 max-h-72 overflow-auto whitespace-pre-wrap" data-testid="compare-part">
        {lines.map((l, i) => (
          <div key={i} className={l.kind === "del" ? "text-gules-text" : l.kind === "add" ? "text-vert-text" : undefined}>
            <span aria-hidden className="subtle">
              {l.kind === "del" ? "- " : l.kind === "add" ? "+ " : "  "}
            </span>
            {l.text || " "}
          </div>
        ))}
      </div>
    </div>
  );
}

const lineCounts = (lines: DiffLine[]) => `+${lines.filter((l) => l.kind === "add").length} −${lines.filter((l) => l.kind === "del").length}`;

function CompareVersions({ versions, currentVersion }: { versions: TemplateVersion[]; currentVersion: number }) {
  const newest = versions[0];
  const [fromPicked, setFromPicked] = useState<number | undefined>(undefined);
  const [toPicked, setToPicked] = useState<number | undefined>(undefined);
  if (!newest) return null;
  if (versions.length < 2) {
    return (
      <p className="meta mt-5" data-testid="template-compare">
        Save another version to compare versions.
      </p>
    );
  }
  const fromVersion = versions.find((v) => v.version === fromPicked)?.version ?? versions[1]!.version;
  const toVersion = versions.find((v) => v.version === toPicked)?.version ?? newest.version;
  const from = versions.find((v) => v.version === fromVersion)!;
  const to = versions.find((v) => v.version === toVersion)!;
  const diff = diffTemplateVersions(from, to);
  const options = (selected: number, set: (n: number) => void, label: string, testid: string) => (
    <div className="field">
      <Label htmlFor={testid}>{label}</Label>
      <select id={testid} className="select" value={selected} onChange={(e) => set(Number(e.target.value))} data-testid={testid}>
        {versions.map((v) => (
          <option key={v.version} value={v.version}>
            v{v.version}
            {v.version === currentVersion ? " (current)" : ""}
          </option>
        ))}
      </select>
    </div>
  );

  return (
    <div className="mt-6 grid gap-4" data-testid="template-compare">
      <div className="grid items-end gap-4 sm:grid-cols-[auto_auto_auto]">
        <h3 className="text-sm font-medium">Compare versions</h3>
        {options(fromVersion, setFromPicked, "From", "compare-from")}
        {options(toVersion, setToPicked, "To", "compare-to")}
      </div>
      {diff.identical ? (
        <p className="meta" data-testid="compare-summary">
          v{from.version} and v{to.version} are identical.
        </p>
      ) : (
        <>
          <p className="meta" data-testid="compare-summary">
            {diff.subjectChanged ? "Subject changed" : "Subject unchanged"} · HTML {lineCounts(diff.html)} · Plain text {lineCounts(diff.text)}
            {diff.addedVariables.length > 0 && <> · added {diff.addedVariables.map((n) => `{{${n}}}`).join(", ")}</>}
            {diff.removedVariables.length > 0 && <> · removed {diff.removedVariables.map((n) => `{{${n}}}`).join(", ")}</>}
          </p>
          {diff.subjectChanged && (
            <div className="grid gap-1" data-testid="compare-subject">
              <p className="mono text-gules-text">
                <span aria-hidden className="subtle">- </span>
                {from.subject}
              </p>
              <p className="mono text-vert-text">
                <span aria-hidden className="subtle">+ </span>
                {to.subject}
              </p>
            </div>
          )}
          <DiffPart title="HTML" lines={diff.html} />
          <DiffPart title="Plain text" lines={diff.text} />
        </>
      )}
    </div>
  );
}

function Detail({ summaryId }: { summaryId: string }) {
  const project = useProject();
  const navigate = useNavigate();
  const templateQ = useTemplate(summaryId);
  const versionsQ = useTemplateVersions(summaryId);
  const preview = usePreviewTemplate();
  const del = useDeleteTemplate();
  const [pinned, setPinned] = useState<number | undefined>(undefined);
  const [values, setValues] = useState<Record<string, string>>({});
  const [rendered, setRendered] = useState<Rendered | null>(null);
  const [previewError, setPreviewError] = useState<string | null>(null);
  const [part, setPart] = useState<"html" | "text">("html");
  const [width, setWidth] = useState<"desktop" | "mobile">("desktop");
  const [testOpen, setTestOpen] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);

  const template = templateQ.data;
  const versions = versionsQ.data?.data;
  const effectiveVersion = pinned ?? template?.version ?? 0;
  const selected = versions?.find((v) => v.version === effectiveVersion);
  const varNames = selected?.variables ?? template?.variables ?? [];

  const pickVersion = (n: number) => {
    setPinned(n);
    setRendered(null);
    setPreviewError(null);
  };

  const runPreview = async () => {
    setPreviewError(null);
    try {
      const vars = filledVars(values);
      const out = await preview.mutateAsync({
        id: summaryId,
        body: { ...(Object.keys(vars).length > 0 ? { variables: vars } : {}), ...(pinned !== undefined ? { version: pinned } : {}) },
      });
      setRendered(out);
      setPart(out.html ? "html" : "text");
    } catch (err) {
      setRendered(null);
      setPreviewError(errText(err));
    }
  };

  const remove = async () => {
    try {
      await del.mutateAsync(summaryId);
      setConfirmDelete(false);
      toast.success("Template deleted", { description: "Sent emails keep their rendered content." });
      void navigate(`/p/${project}/templates`);
    } catch (err) {
      toast.error("Not deleted", { description: errText(err) });
    }
  };

  if (templateQ.isError) return <ErrorState error={templateQ.error} retry={() => void templateQ.refetch()} />;
  if (!template || !versions) return <Loading rows={4} />;

  // No scripts, no same origin, no remote loads: the preview cannot reach out.
  const csp = `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; img-src data:">`;

  return (
    <>
      <PageHead
        eyebrow={
          <>
            <span className="pill">
              Version {template.version}
              <CopyButton value={template.id} label="Copy template id" />
            </span>
            <span className="mono subtle text-sm">{template.id}</span>
          </>
        }
        title={template.name}
        sub={template.subject}
        actions={
          <>
            <CurlButton path={`/v1/templates/${template.id}`} />
            <Button variant="danger" onClick={() => setConfirmDelete(true)} data-testid="template-delete">
              <Trash2 />
              Delete
            </Button>
            <Button onClick={() => setTestOpen(true)} data-testid="template-test-open">
              <Send />
              Send test
            </Button>
          </>
        }
      />

      <div className="grid items-start gap-8 xl:grid-cols-2">
        <Editor key={`${template.id}-${template.version}`} template={template} />

        <section className="card" aria-label="Preview" data-testid="template-preview-panel">
          <div className="card-head">
            <h2>Preview</h2>
            <span className="meta">Version {effectiveVersion}. Rendering creates no email.</span>
          </div>
          <div className="grid gap-4">
            <VarInputs names={varNames} values={values} onChange={(name, value) => setValues((v) => ({ ...v, [name]: value }))} />
            {previewError && (
              <p className="text-sm text-gules-text" role="alert" data-testid="preview-error">
                {previewError}
              </p>
            )}
            {rendered ? (
              <div>
                <p className="mb-3 font-medium" data-testid="rendered-subject">
                  {rendered.subject}
                </p>
                <div className="row mb-3 flex-wrap">
                  <Seg label="Width" value={width} onChange={setWidth} options={[{ value: "desktop", label: "Desktop" }, { value: "mobile", label: "Mobile" }]} />
                  <Seg label="Part" value={part} onChange={setPart} options={[{ value: "html", label: "HTML" }, { value: "text", label: "Plain text" }]} />
                  <span className="ml-auto text-xs text-fg-subtle">Sandboxed. Remote images and scripts blocked.</span>
                </div>
                {part === "html" && rendered.html ? (
                  <iframe title="Template preview" sandbox="" srcDoc={csp + rendered.html} className="mail-frame" style={{ width: width === "mobile" ? 390 : "100%" }} data-testid="template-preview" />
                ) : (
                  <pre className="code whitespace-pre-wrap" data-testid="template-preview-text">
                    {rendered.text ?? "This version has no plain-text part."}
                  </pre>
                )}
              </div>
            ) : (
              <p className="text-sm text-fg-subtle">Fill the variables and render a preview. Nothing is sent.</p>
            )}
            <div>
              <Button variant="secondary" onClick={() => void runPreview()} disabled={preview.isPending} data-testid="template-preview-btn">
                <Eye />
                {preview.isPending ? "Rendering" : "Render preview"}
              </Button>
            </div>
          </div>
        </section>
      </div>

      <section className="section" aria-label="Versions" data-testid="template-versions">
        <div className="section-head">
          <h2>Versions</h2>
          <span className="meta">Select a version to preview or test-send it, or compare two versions.</span>
        </div>
        {versionsQ.isError ? (
          <ErrorState error={versionsQ.error} retry={() => void versionsQ.refetch()} />
        ) : (
          <>
            <table className="table table-plain" aria-label="Template versions">
              <thead>
                <tr>
                  <th scope="col" style={{ width: 130 }}>Version</th>
                  <th scope="col">Subject</th>
                  <th scope="col" style={{ width: 220 }}>Variables</th>
                  <th scope="col" className="num" style={{ width: 170 }}>
                    Created
                  </th>
                </tr>
              </thead>
              <tbody>
                {versions.map((v) => (
                  <tr key={v.version} aria-selected={v.version === effectiveVersion} tabIndex={0} onClick={() => pickVersion(v.version)} onKeyDown={(e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); pickVersion(v.version); } }} data-testid="version-row">
                    <td>
                      <span className="font-medium">v{v.version}</span>
                      {v.version === template.version && <span className="subtle"> current</span>}
                    </td>
                    <td className="trunc">{v.subject}</td>
                    <td className="mono subtle">{v.variables.map((n) => `{{${n}}}`).join(" ") || "—"}</td>
                    <td className="num subtle">{formatDateTime(v.created_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
            {selected && (
              <div className="mt-5 grid gap-4" data-testid="version-detail">
                {selected.html && (
                  <>
                    <h3 className="text-sm font-medium">HTML at v{selected.version}</h3>
                    <pre className="code max-h-72 overflow-auto whitespace-pre-wrap">{selected.html}</pre>
                  </>
                )}
                {selected.text && (
                  <>
                    <h3 className="text-sm font-medium">Plain text at v{selected.version}</h3>
                    <pre className="code max-h-72 overflow-auto whitespace-pre-wrap">{selected.text}</pre>
                  </>
                )}
              </div>
            )}
            <CompareVersions versions={versions} currentVersion={template.version} />
          </>
        )}
      </section>

      <TestSendDialog
        open={testOpen}
        onOpenChange={setTestOpen}
        templateId={template.id}
        version={effectiveVersion}
        varNames={varNames}
        values={values}
        onVarChange={(name, value) => setValues((v) => ({ ...v, [name]: value }))}
      />

      <Dialog open={confirmDelete} onOpenChange={setConfirmDelete}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="delete-template">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">Delete {template.name}?</DialogTitle>
            <DialogDescription>
              The template and its versions are deleted. Emails already sent keep their rendered content, template_id and resolved version; future
              sends to this id will fail.
            </DialogDescription>
          </DialogHeader>
          <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
            <Button variant="secondary" onClick={() => setConfirmDelete(false)}>
              Cancel
            </Button>
            <Button variant="danger" onClick={() => void remove()} disabled={del.isPending} data-testid="delete-template-confirm">
              {del.isPending ? "Deleting" : "Delete template"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}

export default function Templates() {
  const { id } = useParams();
  const project = useProject();
  const navigate = useNavigate();
  const templates = useTemplates();
  const [creating, setCreating] = useState(false);
  const list = templates.data?.data ?? [];

  if (templates.isError) return <ErrorState error={templates.error} retry={() => void templates.refetch()} />;
  if (!templates.data) return <Loading rows={4} />;

  const newButton = (
    <Button onClick={() => setCreating(true)} data-testid="template-new">
      <Plus />
      New template
    </Button>
  );

  return (
    <div data-testid="templates">
      {list.length === 0 ? (
        <>
          <PageHead title="Templates" sub="Stored subject and bodies with variables, versioned and sent by id." actions={newButton} />
          <Empty title="No templates yet" action={newButton}>
            A template renders once per send from a stored version, so edits never rewrite sent mail. Create one, preview it with sample
            variables, and send a test.
          </Empty>
        </>
      ) : (
        <>
          <nav className="switcher" aria-label="Templates">
            {list.map((t) => (
              <button
                key={t.id}
                type="button"
                className="chip"
                aria-pressed={t.id === id}
                onClick={() => void navigate(`/p/${project}/templates/${t.id}`, { replace: true })}
                data-testid="template-chip"
              >
                {t.name}
                <span className="sub">v{t.version}</span>
              </button>
            ))}
            <button type="button" className="chip add" onClick={() => setCreating(true)} data-testid="template-new-chip">
              <Plus size={16} />
              New template
            </button>
          </nav>
          {id && list.some((t) => t.id === id) ? (
            <Detail key={id} summaryId={id} />
          ) : id ? (
            <ErrorState error={new Error("This template is not in this project.")} />
          ) : list[0] ? (
            <Navigate to={list[0].id} replace />
          ) : null}
        </>
      )}
      <CreateDialog open={creating} onOpenChange={setCreating} />
    </div>
  );
}
