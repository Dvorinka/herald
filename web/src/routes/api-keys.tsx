import { Select } from "@/components/ui/select";
import { Copy, KeyRound, Plus, Trash2 } from "lucide-react";
import { useState, type FormEvent } from "react";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useApiKeys, useCreateApiKey, useRevokeApiKey } from "@/api/queries/api-keys";
import { Status } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { formatNumber, formatRelative } from "@/lib/format";
import { t, tn, tText, useLocale } from "@/lib/i18n";
import { LEGACY_SCOPES, SCOPE_GROUPS, toggleScope } from "@/lib/scopes";

type ApiKey = Schemas["ApiKey"];
type CreateResponse = Schemas["CreateApiKeyResponse"];
type Scope = NonNullable<Schemas["CreateApiKeyRequest"]["scopes"]>[number];

// SAFETY: LEGACY_SCOPES values are the four legacy scope literals, all
// members of the spec's scope enum (mirrored in lib/scopes.ts).
const SCOPES: readonly { value: Scope; label: string; help: string }[] = LEGACY_SCOPES.map((s) => ({
  value: s.value as Scope,
  label: s.label,
  help: s.help,
}));

const DAY = 86_400_000;
const expiryDays = (p: "30d" | "90d" | "1y") => (p === "30d" ? 30 : p === "90d" ? 90 : 365);
const expired = (k: ApiKey) => k.expires_at != null && new Date(k.expires_at).getTime() <= Date.now();
const active = (k: ApiKey) => k.revoked_at == null && !expired(k);
const usedRecently = (k: ApiKey, now = Date.now()) => k.last_used_at != null && now - new Date(k.last_used_at).getTime() < DAY;

function scopeTags(scopes: string[]) {
  return (
    <span className="flex flex-wrap gap-1.5">
      {scopes.map((s) => <span key={s} className="tag">{s}</span>)}
    </span>
  );
}

export function CreateKeyDialog({ open, onOpenChange, defaultScopes = ["read"], onCreated }: { open: boolean; onOpenChange: (open: boolean) => void; defaultScopes?: Scope[]; onCreated?: (created: CreateResponse) => void }) {
  useLocale();
  const create = useCreateApiKey();
  const [name, setName] = useState("");
  const [expiryPreset, setExpiryPreset] = useState<"never" | "30d" | "90d" | "1y">("never");
  const [cidrsText, setCidrsText] = useState("");
  const [scopes, setScopes] = useState<Scope[]>(defaultScopes);
  const [error, setError] = useState<string | null>(null);
  const [created, setCreated] = useState<CreateResponse | null>(null);
  const [stored, setStored] = useState(false);

  const close = (next: boolean) => {
    onOpenChange(next);
    if (!next) {
      setName("");
      setScopes(defaultScopes);
      setError(null);
      setCreated(null);
      setStored(false);
    }
  };
  const toggle = (scope: Scope) => {
    setScopes((current) => toggleScope(current, scope));
  };
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    try {
      const expiresAt = expiryPreset === "never" ? undefined : new Date(Date.now() + expiryDays(expiryPreset) * DAY).toISOString();
      const allowedCidrs = cidrsText.split(/[\s,]+/).filter((x) => x !== "");
      const key = await create.mutateAsync({
        name: name.trim(), scopes, mode: "live",
        ...(expiresAt ? { expires_at: expiresAt } : {}),
        ...(allowedCidrs.length > 0 ? { allowed_cidrs: allowedCidrs } : {}),
      });
      setCreated(key);
      onCreated?.(key);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.message} (${err.code})` : t("The request failed."));
    }
  };
  const copySecret = () => {
    if (!created) return;
    void navigator.clipboard.writeText(created.key).then(() => toast.success(t("API key copied"), { description: t("herald will not show it again.") }));
  };
  const requestOpenChange = (next: boolean) => {
    if (!next && created) return;
    close(next);
  };

  return (
    <Dialog open={open} onOpenChange={requestOpenChange}>
      <DialogContent className="max-h-[90vh] gap-5 overflow-y-auto rounded-[20px] p-6 sm:max-w-lg" data-testid="create-key-dialog">
        {created ? (
          <>
            <DialogHeader>
              <DialogTitle className="text-lg font-semibold">{t("Store this key now")}</DialogTitle>
              <DialogDescription>{t("herald stores only its hash. This is the only time the plaintext key is shown.")}</DialogDescription>
            </DialogHeader>
            <div className="grid gap-3">
              <div className="field">
                <span className="field-label">{t("API key")}</span>
                <div className="flex items-center gap-2">
                  <code className="code min-w-0 flex-1 overflow-x-auto whitespace-nowrap px-3 py-2" data-testid="created-key-value">{created.key}</code>
                  <Button variant="secondary" size="icon" aria-label={t("Copy API key")} onClick={copySecret}><Copy /></Button>
                </div>
              </div>
              <label className="flex items-start gap-2 text-sm text-fg-muted">
                <input type="checkbox" className="mt-1 size-4 accent-current" checked={stored} onChange={(e) => setStored(e.target.checked)} data-testid="stored-key" />
                <span>{t("I have stored this key somewhere safe.")}</span>
              </label>
            </div>
            <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
              <Button onClick={() => close(false)} disabled={!stored} data-testid="done-create-key">{t("Done")}</Button>
            </DialogFooter>
          </>
        ) : (
          <>
            <DialogHeader>
              <DialogTitle className="text-lg font-semibold">{t("Create API key")}</DialogTitle>
              <DialogDescription>{t("Keys authenticate the public API. New keys start read-only; add write scopes only when needed.")}</DialogDescription>
            </DialogHeader>
            <form id="create-key-form" className="grid gap-4" onSubmit={(e) => void submit(e)}>
              <div className="field">
                <Label htmlFor="key-name">{t("Name")}</Label>
                <Input id="key-name" required maxLength={120} value={name} onChange={(e) => setName(e.target.value)} placeholder="Production sender" data-testid="key-name" />
              </div>
              <fieldset className="field">
                <legend className="field-label">{t("Scopes")}</legend>
                <p className="field-help">{t("Legacy bundles keep their original rights. Or pick exact per-resource actions below; a key then gets only those.")}</p>
                <div className="grid gap-2">
                  {SCOPES.map((scope) => (
                    <div key={scope.value} className="flex items-start gap-3 rounded-md border border-border-strong px-3 py-2 text-sm has-checked:border-fg has-checked:bg-bg-hover">
                      <input id={`scope-${scope.value}`} type="checkbox" className="mt-1 size-4 accent-current" checked={scopes.includes(scope.value)} onChange={() => toggle(scope.value)} data-testid={`scope-${scope.value}`} />
                      <Label htmlFor={`scope-${scope.value}`} className="grid gap-0.5 font-normal">
                        <span className="font-medium">{tText(scope.label)}</span>
                        <span className="text-fg-muted">{tText(scope.help)}</span>
                      </Label>
                    </div>
                  ))}
                </div>
                <div className="grid gap-3">
                  {SCOPE_GROUPS.map((group) => (
                    <fieldset key={group.resource} className="grid gap-2">
                      <legend className="text-sm font-medium">{tText(group.label)}</legend>
                      <div className="flex flex-wrap gap-2">
                        {group.scopes.map((scope) => (
                          <div key={scope.value} className="flex items-start gap-2 rounded-md border border-border-strong px-2.5 py-1.5 text-sm has-checked:border-fg has-checked:bg-bg-hover">
                            <input id={`scope-${scope.value}`} type="checkbox" className="mt-1 size-4 accent-current" checked={scopes.includes(/* SAFETY: scope.value only comes from lib/scopes.ts vocabulary, all members of the spec scope enum. */ scope.value as Scope)} onChange={() => toggle(/* SAFETY: same invariant as checked above; scope.value is only ever a lib/scopes.ts vocabulary value. */ scope.value as Scope)} data-testid={`scope-${scope.value}`} />
                            <Label htmlFor={`scope-${scope.value}`} className="grid gap-0.5 font-normal">
                              <span className="font-medium">{tText(scope.label)} <span className="mono text-xs text-fg-muted">{scope.value}</span></span>
                              <span className="text-fg-muted">{tText(scope.help, { resource: tText(group.label).toLowerCase() })}</span>
                            </Label>
                          </div>
                        ))}
                      </div>
                    </fieldset>
                  ))}
                </div>
                {scopes.length === 0 && <p className="field-help text-gules-text">{t("Choose at least one scope.")}</p>}
              </fieldset>
              <div className="grid gap-2">
                <Label htmlFor="key-expiry">{t("Expires")}</Label>
                <Select
                  id="key-expiry"
                  className="h-10 w-full rounded-md border border-border-strong bg-bg px-3 text-md text-fg outline-none focus-visible:border-fg"
                  value={expiryPreset}
                  onChange={(e) => { const v = e.target.value; if (v === "never" || v === "30d" || v === "90d" || v === "1y") setExpiryPreset(v); }}
                  data-testid="key-expiry"
                >
                  <option value="never">{t("Never")}</option>
                  <option value="30d">{t("In 30 days")}</option>
                  <option value="90d">{t("In 90 days")}</option>
                  <option value="1y">{t("In 1 year")}</option>
                </Select>
              </div>
              <div className="grid gap-2">
                <Label htmlFor="key-cidrs">{t("Allowed client IPs / CIDRs (optional)")}</Label>
                <Input id="key-cidrs" value={cidrsText} onChange={(e) => setCidrsText(e.target.value)} placeholder="203.0.113.0/24, 198.51.100.7" spellCheck={false} data-testid="key-cidrs" aria-describedby="key-cidrs-hint" />
                <p id="key-cidrs-hint" className="field-help">{t("Comma-separated CIDR prefixes or IPs. Empty allows any IP. Enforced on the HTTP API.")}</p>
              </div>
              {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
            </form>
            <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
              <Button variant="secondary" onClick={() => close(false)}>{t("Cancel")}</Button>
              <Button type="submit" form="create-key-form" disabled={create.isPending || name.trim() === "" || scopes.length === 0} data-testid="create-key-submit">
                {create.isPending ? t("Creating") : t("Create API key")}
              </Button>
            </DialogFooter>
          </>
        )}
      </DialogContent>
    </Dialog>
  );
}

function RevokeKeyDialog({ apiKey, onClose }: { apiKey: ApiKey | null; onClose: () => void }) {
  useLocale();
  const revoke = useRevokeApiKey();
  const [confirmation, setConfirmation] = useState("");
  const [error, setError] = useState<string | null>(null);
  const needsTyping = apiKey != null && usedRecently(apiKey);
  const close = () => {
    setConfirmation("");
    setError(null);
    onClose();
  };
  const submit = async () => {
    if (!apiKey) return;
    setError(null);
    try {
      await revoke.mutateAsync(apiKey.id);
      toast.success(t("Key revoked"), { description: apiKey.name });
      close();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.message} (${err.code})` : t("The request failed."));
    }
  };

  return (
    <Dialog open={apiKey !== null} onOpenChange={(open) => { if (!open) close(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="revoke-key-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Revoke {name}", { name: apiKey?.name ?? "" })}</DialogTitle>
          <DialogDescription>{t("Revocation is immediate and cannot be undone. Applications using this key will fail authentication.")}</DialogDescription>
        </DialogHeader>
        {needsTyping && apiKey && (
          <div className="field">
            <Label htmlFor="revoke-confirmation">{t("This key was used in the last 24 hours. Type its name to confirm.")}</Label>
            <Input id="revoke-confirmation" value={confirmation} onChange={(e) => setConfirmation(e.target.value)} placeholder={apiKey.name} data-testid="revoke-confirmation" />
          </div>
        )}
        {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={close}>{t("Cancel")}</Button>
          <Button variant="danger" onClick={() => void submit()} disabled={revoke.isPending || (needsTyping && confirmation !== apiKey?.name)} data-testid="confirm-revoke-key">
            {revoke.isPending ? t("Revoking") : t("Revoke key")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export default function ApiKeys() {
  useLocale();
  const keys = useApiKeys();
  const [creating, setCreating] = useState(false);
  const [revoking, setRevoking] = useState<ApiKey | null>(null);
  const list = keys.data?.data ?? [];
  const activeCount = list.filter(active).length;

  if (keys.isError) return <ErrorState error={keys.error} retry={() => void keys.refetch()} />;
  if (!keys.data) return <Loading rows={4} />;

  return (
    <>
      <PageHead
        title={t("API keys")}
        sub={t("Credentials applications use to call the public API. Plaintext keys are shown once; herald stores only hashes.")}
        actions={
          <>
            <CurlButton path="/v1/api-keys" />
            <Button onClick={() => setCreating(true)} data-testid="open-create-key"><Plus />{t("Create API key")}</Button>
          </>
        }
      />
      {list.length === 0 ? (
        <Empty title={t("No API keys yet")} action={<Button onClick={() => setCreating(true)}><Plus />{t("Create API key")}</Button>}>
          {t("Create a scoped key for each application or pusher. A leaked key can then be revoked without rotating the rest.")}
        </Empty>
      ) : (
        <section className="section" aria-labelledby="api-keys-heading">
          <div className="section-head">
            <h2 id="api-keys-heading">{t("Keys")}</h2>
            <span className="meta">{tn(activeCount, "{count} active")}{list.length - activeCount > 0 ? t(", {count} revoked", { count: formatNumber(list.length - activeCount) }) : ""}</span>
          </div>
          <table className="table table-stack" aria-label={t("API keys")} data-testid="api-keys-table">
            <colgroup>
              <col style={{ width: 110 }} />
              <col />
              <col style={{ width: 210 }} />
              <col style={{ width: 110 }} />
              <col style={{ width: 130 }} />
              <col style={{ width: 130 }} />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">{t("Status")}</th>
                <th scope="col">{t("Name and prefix")}</th>
                <th scope="col" data-sm="hide">{t("Scopes")}</th>
                <th scope="col" data-sm="hide">{t("Created")}</th>
                <th scope="col" className="num" data-sm="hide">{t("Last used")}</th>
                <th scope="col" className="num" data-sm="end"><span className="sr-only">{t("Actions")}</span></th>
              </tr>
            </thead>
            <tbody>
              {list.map((key) => (
                <tr key={key.id} data-testid="api-key-row">
                  <td><Status status={active(key) ? "enabled" : "disabled"}>{key.revoked_at ? t("Revoked") : expired(key) ? t("Expired") : t("Active")}</Status></td>
                  <td>
                    <div className="two">
                      <span>{key.name}</span>
                      <span className="s mono" title={key.id}>{key.prefix}…{key.expires_at ? ` · ${t("expires {date}", { date: formatRelative(key.expires_at) })}` : ""}{(key.allowed_cidrs?.length ?? 0) > 0 ? ` · ${t("{count} IP ranges", { count: formatNumber(key.allowed_cidrs?.length ?? 0) })}` : ""}</span>
                    </div>
                  </td>
                  <td data-sm="hide">{scopeTags(key.scopes)}</td>
                  <td className="subtle" data-sm="hide" title={key.created_at}>{formatRelative(key.created_at)}</td>
                  <td className="num subtle" data-sm="hide" title={key.last_used_at ?? t("Never used")}>{key.last_used_at ? formatRelative(key.last_used_at) : t("Never")}</td>
                  <td className="num" data-sm="end">
                    {active(key) && (
                      <Button variant="danger" size="sm" onClick={() => setRevoking(key)} data-testid={`revoke-${key.id}`}>
                        <Trash2 />{t("Revoke")}
                      </Button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          <div className="list-foot">
            <span><KeyRound size={14} /> {t("Keys are project-scoped. The admin scope passes every scope check.")}</span>
          </div>
        </section>
      )}
      <CreateKeyDialog open={creating} onOpenChange={setCreating} />
      <RevokeKeyDialog apiKey={revoking} onClose={() => setRevoking(null)} />
    </>
  );
}
