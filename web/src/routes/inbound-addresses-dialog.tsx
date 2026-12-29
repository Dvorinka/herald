import { Select } from "@/components/ui/select";
import { Copy, Trash2 } from "lucide-react";
import { useState, type FormEvent } from "react";
import { Link } from "react-router";
import { toast } from "sonner";

import { ApiError } from "@/api/client";
import { useDomains } from "@/api/queries/domains";
import { useCreateInboundAddress, useDeleteInboundAddress, useInboundAddresses } from "@/api/queries/inbound";
import { Status } from "@/components/brand/marks";
import { ErrorState, Loading, Seg } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { formatDateTime, formatRelative } from "@/lib/format";
import { t, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";

const TTL_OPTIONS = [
  { value: "3600", label: "1 hour" },
  { value: "86400", label: "24 hours" },
  { value: "604800", label: "7 days" },
  { value: "2592000", label: "30 days" },
] as const;

const copyAddress = (address: string) => {
  void navigator.clipboard
    .writeText(address)
    .then(() => toast.success(t("Address copied")))
    .catch(() => toast.error(t("Could not copy address")));
};

export function InboundAddressesDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  useLocale();
  const project = useProject();
  const addresses = useInboundAddresses();
  const domains = useDomains();
  const create = useCreateInboundAddress();
  const remove = useDeleteInboundAddress();
  const [mode, setMode] = useState<"agent" | "named">("agent");
  const [localPart, setLocalPart] = useState("");
  const [domain, setDomain] = useState("");
  const [ttl, setTtl] = useState("3600");
  const [latest, setLatest] = useState<{ id: string; address: string } | null>(null);

  const receiving = (domains.data?.data ?? []).filter((d) => d.receiving);
  const selectedDomain = receiving.some((d) => d.name === domain) ? domain : (receiving[0]?.name ?? "");
  const rows = addresses.data?.data ?? [];

  const close = () => {
    setLatest(null);
    onClose();
  };

  const copy = copyAddress;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!selectedDomain) return;
    try {
      const created = mode === "named"
        ? await create.mutateAsync({
            address: `${localPart.trim() || "*"}@${selectedDomain}`,
            ...(ttl !== "never" ? { expires_in: Number(ttl) } : {}),
          })
        : await create.mutateAsync({ domain: selectedDomain, expires_in: Number(ttl === "never" ? "3600" : ttl) });
      setLatest({ id: created.id, address: created.address });
      if (mode === "named") setLocalPart("");
      toast.success(mode === "named" ? t("Inbound address created") : t("Agent inbox created"), { description: created.address });
    } catch (err) {
      toast.error(t("Could not create inbox"), { description: err instanceof ApiError ? err.message : t("The request failed.") });
    }
  };

  const del = async (id: string, address: string) => {
    try {
      await remove.mutateAsync(id);
      if (latest?.id === id) setLatest(null);
      toast.success(t("Inbox address deleted"), { description: address });
    } catch (err) {
      toast.error(t("Could not delete inbox address"), { description: err instanceof ApiError ? err.message : t("The request failed.") });
    }
  };

  return (
    <Dialog open={open} onOpenChange={(o) => { if (!o) close(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-2xl" data-testid="inbound-addresses-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Inbox addresses")}</DialogTitle>
          <DialogDescription>
            {t("Receiving addresses for this project. Generate an expiring agent inbox, then long-poll GET /v1/inbound?to=<address>&wait=30 to read its mail.")}
          </DialogDescription>
        </DialogHeader>

        {!domains.data ? (
          domains.isError ? <ErrorState error={domains.error} retry={() => void domains.refetch()} /> : <Loading rows={2} />
        ) : receiving.length === 0 ? (
          <p className="text-sm text-fg-muted">
            {t("No receiving domain yet. Add one under Domains to create an inbox address.")}{" "}
            <Link className="link" to={`/p/${project}/domains`} onClick={close}>{t("Open domains")}</Link>
          </p>
        ) : (
          <div className="grid gap-3">
            <Seg<"agent" | "named">
              label={t("Address type")}
              value={mode}
              onChange={(next) => {
                setMode(next);
                if (next === "named") setTtl("never");
                else if (ttl === "never") setTtl("3600");
              }}
              options={[
                { value: "agent", label: t("Agent inbox") },
                { value: "named", label: t("Named / catch-all") },
              ]}
            />
            <form className={mode === "named" ? "grid gap-3 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_9rem_auto] sm:items-end" : "grid gap-3 sm:grid-cols-[minmax(0,1fr)_10rem_auto] sm:items-end"} onSubmit={(e) => void submit(e)} data-testid="inbound-address-form">
              {mode === "named" && (
                <div className="field">
                  <Label htmlFor="inbox-local">{t("Mailbox or *")}</Label>
                  <Input id="inbox-local" value={localPart} onChange={(e) => setLocalPart(e.target.value)} placeholder="invoices" data-testid="inbox-local" />
                </div>
              )}
              <div className="field">
                <Label htmlFor="inbox-domain">{t("Receiving domain")}</Label>
                <Select id="inbox-domain" className="select" value={selectedDomain} onChange={(e) => setDomain(e.target.value)} data-testid="inbox-domain">
                  {receiving.map((d) => <option key={d.id} value={d.name}>{d.name}</option>)}
                </Select>
              </div>
              <div className="field">
                <Label htmlFor="inbox-ttl">{t("Expires")}</Label>
                <Select id="inbox-ttl" className="select" value={ttl} onChange={(e) => setTtl(e.target.value)} data-testid="inbox-ttl">
                  {mode === "named" && <option value="never">{t("Never (permanent)")}</option>}
                  {TTL_OPTIONS.map((o) => <option key={o.value} value={o.value}>{t(o.label)}</option>)}
                </Select>
              </div>
              <Button type="submit" disabled={create.isPending || !selectedDomain} data-testid="create-inbox-address">
                {create.isPending ? t("Creating…") : mode === "named" ? t("Add address") : t("Create inbox")}
              </Button>
            </form>
            <div className="flex flex-wrap gap-3 text-xs text-fg-muted">
              <Link className="link" to={`/p/${project}/setup?role=receiving`} onClick={close}>{t("Add receiving domain")}</Link>
              <Link className="link" to={`/p/${project}/providers?tab=inbound`} onClick={close}>{t("Inbound sources")}</Link>
              <Link className="link" to={`/p/${project}/routes`} onClick={close}>{t("Inbound routes")}</Link>
            </div>
          </div>
        )}

        {latest && (
          <div className="rounded-xl border border-border bg-bg-sunken p-3" data-testid="inbound-address-created">
            <div className="meta">{t("Agent inbox ready")}</div>
            <div className="mt-1 flex flex-wrap items-center gap-2">
              <code className="font-mono text-sm break-all" data-testid="inbound-address-new">{latest.address}</code>
              <Button type="button" variant="secondary" size="sm" onClick={() => copy(latest.address)}>
                <Copy />
                {t("Copy address")}
              </Button>
            </div>
            <p className="mt-2 text-sm text-fg-muted">
              {t("Wait for mail with")} <code className="font-mono break-all">GET /v1/inbound?to={latest.address}&amp;wait=30</code>
            </p>
          </div>
        )}

        {addresses.isError ? (
          <ErrorState error={addresses.error} retry={() => void addresses.refetch()} />
        ) : !addresses.data ? (
          <Loading rows={2} />
        ) : rows.length === 0 ? (
          <p className="text-sm text-fg-muted" data-testid="inbound-addresses-empty">{t("No inbox addresses yet.")}</p>
        ) : (
          <div className="overflow-x-auto">
            <table className="table table-plain table-compact" aria-label={t("Inbox addresses")} data-testid="inbound-addresses-table">
              <thead>
                <tr>
                  <th scope="col">{t("Address")}</th>
                  <th scope="col">{t("Status")}</th>
                  <th scope="col">{t("Expires")}</th>
                  <th scope="col"><span className="sr-only">{t("Delete")}</span></th>
                </tr>
              </thead>
              <tbody>
                {rows.map((a) => (
                  <tr key={a.id} data-testid="inbound-address-row">
                    <td className="font-mono text-sm break-all">{a.address}</td>
                    <td><Status status={a.expired ? "suppressed" : "received"}>{a.expired ? t("Expired") : t("Active")}</Status></td>
                    <td className="subtle" title={a.expires_at ? formatDateTime(a.expires_at) : undefined}>
                      {a.expires_at ? formatRelative(a.expires_at) : t("Never")}
                    </td>
                    <td className="num">
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        aria-label={t("Delete {address}", { address: a.address })}
                        title={t("Delete {address}", { address: a.address })}
                        disabled={remove.isPending}
                        onClick={() => void del(a.id, a.address)}
                        data-testid={`delete-inbound-address-${a.id}`}
                      >
                        <Trash2 />
                      </Button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}

        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={close} data-testid="inbound-addresses-close">{t("Close")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
