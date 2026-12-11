import { Pencil, PlugZap, Plus, Trash2 } from "lucide-react";
import { useState, type FormEvent, type ReactNode } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useCreateProvider, useDeleteProvider, useDomains, useProviders, useTestProviderConnection, useUpdateProvider } from "@/api/queries";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { formatRelative } from "@/lib/format";
import { useProject } from "@/lib/project";

type Provider = Schemas["Provider"];
type ProviderType = Schemas["ProviderType"];
export type ProviderSecurity = "starttls" | "tls" | "none";

export interface ProviderForm {
  name: string;
  type: ProviderType;
  region: string;
  accessKeyId: string;
  secretAccessKey: string;
  host: string;
  port: string;
  security: ProviderSecurity;
  username: string;
  password: string;
  helo: string;
}

export const emptyProviderForm: ProviderForm = {
  name: "", type: "ses", region: "", accessKeyId: "", secretAccessKey: "",
  host: "", port: "587", security: "starttls", username: "", password: "", helo: "",
};

/** One-line routing summary: the SES region, or the SMTP host, port and security. */
export function routingSummary(p: Provider): string {
  if (p.type === "ses") return p.region ?? "SES";
  return `${p.host ?? "?"}:${p.port ?? 587} (${p.security ?? "starttls"})`;
}

const portOf = (s: string): number | undefined => {
  const n = Number(s);
  return Number.isInteger(n) && n >= 1 && n <= 65535 ? n : undefined;
};

/** Create payload: routing fields trimmed, empty optional credentials omitted, secrets sent as typed. */
export function createProviderBody(f: ProviderForm): Schemas["CreateProviderRequest"] {
  const name = f.name.trim();
  if (f.type === "ses") {
    // SAFETY: port/security are required by the generated type but ignored for ses by the API.
    return { name, type: "ses", region: f.region.trim(), access_key_id: f.accessKeyId, secret_access_key: f.secretAccessKey, port: 587, security: "starttls" };
  }
  return {
    name, type: "smtp", host: f.host.trim(), port: portOf(f.port) ?? 587, security: f.security,
    ...(f.username !== "" ? { username: f.username } : {}),
    ...(f.password !== "" ? { password: f.password } : {}),
    ...(f.helo.trim() !== "" ? { helo: f.helo.trim() } : {}),
  };
}

/** Partial update payload: only changed fields; blank credential fields mean keep the stored ones. */
export function updateProviderBody(p: Provider, f: ProviderForm): Schemas["UpdateProviderRequest"] {
  const out: Schemas["UpdateProviderRequest"] = {};
  if (f.name.trim() !== "" && f.name.trim() !== p.name) out.name = f.name.trim();
  if (p.type === "ses") {
    if (f.region.trim() !== "" && f.region.trim() !== (p.region ?? "")) out.region = f.region.trim();
    if (f.accessKeyId !== "") out.access_key_id = f.accessKeyId;
    if (f.secretAccessKey !== "") out.secret_access_key = f.secretAccessKey;
  } else {
    if (f.host.trim() !== "" && f.host.trim() !== (p.host ?? "")) out.host = f.host.trim();
    const port = portOf(f.port);
    if (port !== undefined && port !== p.port) out.port = port;
    if (f.security !== p.security) out.security = f.security;
    if (f.helo.trim() !== "" && f.helo.trim() !== (p.helo ?? "")) out.helo = f.helo.trim();
    if (f.username !== "") out.username = f.username;
    if (f.password !== "") out.password = f.password;
  }
  return out;
}

export function formFromProvider(p: Provider): ProviderForm {
  return {
    ...emptyProviderForm,
    name: p.name,
    type: p.type,
    region: p.region ?? "",
    host: p.host ?? "",
    port: String(p.port ?? 587),
    security: p.security ?? "starttls",
    helo: p.helo ?? "",
  };
}

function errText(err: unknown): string {
  return err instanceof ApiError ? `${err.message} (${err.code})` : "The request failed.";
}

function Field({ id, label, help, children }: { id: string; label: string; help?: string; children: ReactNode }) {
  return (
    <div className="field">
      <Label htmlFor={id}>{label}</Label>
      {children}
      {help && <p className="field-help">{help}</p>}
    </div>
  );
}

const selectClass = "h-10 w-full rounded-md border border-border-strong bg-bg px-3 text-md text-fg outline-none focus-visible:border-fg disabled:opacity-50";

function ProviderDialog({ provider, open, onClose }: { provider: Provider | null; open: boolean; onClose: () => void }) {
  const create = useCreateProvider();
  const update = useUpdateProvider();
  const editing = provider !== null;
  const [form, setForm] = useState<ProviderForm>(() => (provider ? formFromProvider(provider) : emptyProviderForm));
  const [error, setError] = useState<string | null>(null);
  const set = (patch: Partial<ProviderForm>) => setForm((f) => ({ ...f, ...patch }));
  const pending = create.isPending || update.isPending;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    try {
      if (provider) {
        const body = updateProviderBody(provider, form);
        if (Object.keys(body).length === 0) {
          toast("No changes to save");
          onClose();
          return;
        }
        const saved = await update.mutateAsync({ id: provider.id, body });
        toast.success("Provider updated", { description: `${saved.name} - ${routingSummary(saved)}` });
      } else {
        const saved = await create.mutateAsync(createProviderBody(form));
        toast.success("Provider created", { description: `${saved.name} - ${routingSummary(saved)}` });
      }
      onClose();
    } catch (err) {
      setError(errText(err));
    }
  };

  const canSubmit = !pending && form.name.trim() !== "" && (editing || (form.type === "ses"
    ? form.region.trim() !== "" && form.accessKeyId.trim() !== "" && form.secretAccessKey.trim() !== ""
    : form.host.trim() !== "" && portOf(form.port) !== undefined));

  const credHelp = editing ? "Leave blank to keep the stored credentials." : undefined;

  return (
    <Dialog open={open} onOpenChange={(o) => { if (!o) onClose(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="provider-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{editing ? `Edit ${provider.name}` : "Add a provider"}</DialogTitle>
          <DialogDescription>
            Credentials are encrypted with the instance key and write-only: herald never returns them after this.
          </DialogDescription>
        </DialogHeader>
        <form id="provider-form" className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <Field id="provider-name" label="Name">
            <Input id="provider-name" required maxLength={120} value={form.name} onChange={(e) => set({ name: e.target.value })} placeholder="Amazon SES (eu-west-1)" data-testid="provider-name" />
          </Field>
          {editing ? (
            <p className="text-sm text-fg-muted">Type <b>{provider.type.toUpperCase()}</b> - a provider's type cannot be changed; create a new provider instead.</p>
          ) : (
            <div className="field">
              <span className="field-label">Type</span>
              <Seg label="Provider type" value={form.type} onChange={(type) => set({ type })} options={[{ value: "ses", label: "SES" }, { value: "smtp", label: "SMTP" }]} />
            </div>
          )}
          {form.type === "ses" ? (
            <>
              <Field id="provider-region" label="Region">
                <Input id="provider-region" required={!editing} maxLength={64} value={form.region} onChange={(e) => set({ region: e.target.value })} placeholder="eu-west-1" data-testid="provider-region" />
              </Field>
              <Field id="provider-access-key-id" label="Access key ID" help={credHelp}>
                <Input id="provider-access-key-id" required={!editing} autoComplete="off" value={form.accessKeyId} onChange={(e) => set({ accessKeyId: e.target.value })} data-testid="provider-access-key-id" />
              </Field>
              <Field id="provider-secret-access-key" label="Secret access key" help={credHelp}>
                <Input id="provider-secret-access-key" type="password" required={!editing} autoComplete="new-password" value={form.secretAccessKey} onChange={(e) => set({ secretAccessKey: e.target.value })} data-testid="provider-secret-access-key" />
              </Field>
            </>
          ) : (
            <>
              <Field id="provider-host" label="SMTP host">
                <Input id="provider-host" required={!editing} maxLength={253} value={form.host} onChange={(e) => set({ host: e.target.value })} placeholder="smtp.example.net" data-testid="provider-host" />
              </Field>
              <div className="grid grid-cols-2 gap-4">
                <Field id="provider-port" label="Port">
                  <Input id="provider-port" inputMode="numeric" value={form.port} onChange={(e) => set({ port: e.target.value })} data-testid="provider-port" />
                </Field>
                <Field id="provider-security" label="Security">
                  <select id="provider-security" className={selectClass} value={form.security} onChange={(e) => { const v = e.target.value; if (v === "starttls" || v === "tls" || v === "none") set({ security: v }); }} data-testid="provider-security">
                    <option value="starttls">STARTTLS</option>
                    <option value="tls">TLS</option>
                    <option value="none">None</option>
                  </select>
                </Field>
              </div>
              <Field id="provider-username" label="Username (optional)" help={editing ? credHelp : undefined}>
                <Input id="provider-username" autoComplete="off" value={form.username} onChange={(e) => set({ username: e.target.value })} data-testid="provider-username" />
              </Field>
              <Field id="provider-password" label="Password (optional)" help={credHelp}>
                <Input id="provider-password" type="password" autoComplete="new-password" value={form.password} onChange={(e) => set({ password: e.target.value })} data-testid="provider-password" />
              </Field>
              <Field id="provider-helo" label="HELO name (optional)">
                <Input id="provider-helo" maxLength={255} value={form.helo} onChange={(e) => set({ helo: e.target.value })} placeholder="mail.example.com" data-testid="provider-helo" />
              </Field>
            </>
          )}
          {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        </form>
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={onClose}>Cancel</Button>
          <Button type="submit" form="provider-form" disabled={!canSubmit} data-testid={editing ? "save-provider-submit" : "create-provider-submit"}>
            {pending ? "Saving" : editing ? "Save changes" : "Add provider"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function DeleteProviderDialog({ provider, usedBy, onClose }: { provider: Provider | null; usedBy: string[]; onClose: () => void }) {
  const del = useDeleteProvider();
  const [error, setError] = useState<string | null>(null);
  const submit = async () => {
    if (!provider) return;
    setError(null);
    try {
      await del.mutateAsync(provider.id);
      toast.success("Provider deleted", { description: provider.name });
      onClose();
    } catch (err) {
      setError(errText(err));
    }
  };
  return (
    <Dialog open={provider !== null} onOpenChange={(o) => { if (!o) onClose(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="delete-provider-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">Delete {provider?.name}</DialogTitle>
          <DialogDescription>
            {usedBy.length > 0
              ? `Still selected by ${usedBy.join(", ")}. Change the domain's provider selection first, or herald refuses the delete.`
              : "No domain selects this provider. Deleting removes its stored credentials for good."}
          </DialogDescription>
        </DialogHeader>
        {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={onClose}>Cancel</Button>
          <Button variant="danger" onClick={() => void submit()} disabled={del.isPending} data-testid="confirm-delete-provider">
            {del.isPending ? "Deleting" : "Delete provider"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export default function Providers() {
  const project = useProject();
  const navigate = useNavigate();
  const { id } = useParams();
  const providers = useProviders();
  const domains = useDomains();
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<Provider | null>(null);
  const [deleting, setDeleting] = useState<Provider | null>(null);
  const [dismissedId, setDismissedId] = useState<string | null>(null);
  const testConnection = useTestProviderConnection();
  const [testingId, setTestingId] = useState<string | null>(null);

  const runTest = (p: Provider) => {
    setTestingId(p.id);
    testConnection.mutate(p.id, {
      onSuccess: (r) => {
        if (r.ok) toast.success("Connection succeeded", { description: `${p.name} - ${r.latency_ms} ms` });
        else toast.error("Connection failed", { description: r.detail ?? `${p.name} could not be reached.` });
      },
      onError: (err) => toast.error("Connection test failed", { description: errText(err) }),
      onSettled: () => setTestingId(null),
    });
  };

  const list = providers.data?.data ?? [];
  const domainList = domains.data?.data ?? [];
  const usedBy = (pid: string) => domainList.filter((d) => d.provider_id === pid).map((d) => d.name);

  // A pv_ id from the palette lands here with its edit dialog open.
  const deepLinked = id && dismissedId !== id ? list.find((p) => p.id === id) : undefined;
  const activeEditing = editing ?? deepLinked ?? null;
  const closeEditing = () => {
    setEditing(null);
    if (id) {
      setDismissedId(id);
      void navigate(`/p/${project}/providers`, { replace: true });
    }
  };

  if (providers.isError) return <ErrorState error={providers.error} retry={() => void providers.refetch()} />;
  if (!providers.data) return <Loading rows={4} />;

  return (
    <>
      <PageHead
        title="Providers"
        sub="Outbound transports a domain can select. Credentials are encrypted at rest and write-only - herald never shows them again."
        actions={
          <>
            <CurlButton path="/v1/providers" />
            <Button onClick={() => setCreating(true)} data-testid="open-create-provider"><Plus />Add provider</Button>
          </>
        }
      />
      {list.length === 0 ? (
        <Empty title="No providers yet" action={<Button onClick={() => setCreating(true)}><Plus />Add provider</Button>}>
          Domains without a selection still send through the instance provider from the environment. Add a provider row to give a domain its own SES or SMTP credentials.
        </Empty>
      ) : (
        <section className="section" aria-labelledby="providers-heading">
          <div className="section-head">
            <h2 id="providers-heading">Providers</h2>
            <span className="meta">{list.length} configured</span>
          </div>
          <table className="table table-stack" aria-label="Providers" data-testid="providers-table">
            <colgroup>
              <col />
              <col style={{ width: 90 }} />
              <col style={{ width: 210 }} />
              <col style={{ width: 110 }} />
              <col style={{ width: 170 }} />
              <col style={{ width: 90 }} />
              <col style={{ width: 260 }} />
            </colgroup>
            <thead>
              <tr>
                <th>Provider</th>
                <th>Type</th>
                <th data-sm="hide">Routing</th>
                <th data-sm="hide">Credentials</th>
                <th data-sm="hide">Used by</th>
                <th data-sm="hide">Updated</th>
                <th className="num" data-sm="end"><span className="sr-only">Actions</span></th>
              </tr>
            </thead>
            <tbody>
              {list.map((p) => {
                const users = usedBy(p.id);
                return (
                  <tr key={p.id} data-testid="provider-row">
                    <td>
                      <div className="two">
                        <span>{p.name}</span>
                        <span className="s mono" title={p.id}>{p.id}</span>
                      </div>
                    </td>
                    <td><span className="tag">{p.type.toUpperCase()}</span></td>
                    <td className="mono subtle" data-sm="hide">{routingSummary(p)}</td>
                    <td data-sm="hide">{p.credentials_set ? <span className="tag">Set</span> : <span className="subtle">Not set</span>}</td>
                    <td data-sm="hide">{users.length > 0 ? users.join(", ") : <span className="subtle">Not selected</span>}</td>
                    <td className="subtle" data-sm="hide" title={p.updated_at}>{formatRelative(p.updated_at)}</td>
                    <td className="num provider-actions" data-sm="end">
                      <span className="flex justify-end gap-2">
                        <Button variant="secondary" size="sm" onClick={() => runTest(p)} disabled={testingId === p.id} data-testid={`test-connection-${p.id}`}><PlugZap />Test</Button>
                        <Button variant="secondary" size="sm" onClick={() => setEditing(p)} data-testid={`edit-${p.id}`}><Pencil />Edit</Button>
                        <Button variant="danger" size="sm" onClick={() => setDeleting(p)} data-testid={`delete-${p.id}`}><Trash2 />Delete</Button>
                      </span>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
          <div className="list-foot">
            <span>A domain selects its provider on the <Link className="link" to={`/p/${project}/domains`}>Domains</Link> screen. Without a selection it uses the instance provider.</span>
          </div>
        </section>
      )}
      {creating && <ProviderDialog key="new" provider={null} open={creating} onClose={() => setCreating(false)} />}
      {activeEditing && <ProviderDialog key={activeEditing.id} provider={activeEditing} open onClose={closeEditing} />}
      <DeleteProviderDialog provider={deleting} usedBy={deleting ? usedBy(deleting.id) : []} onClose={() => setDeleting(null)} />
    </>
  );
}
