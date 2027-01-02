import { CloudUpload, Sparkles, Upload } from "lucide-react";
import { useMemo, useState, type FormEvent } from "react";
import { toast } from "sonner";

import { api, scoped, unwrap } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { t, useLocale } from "@/lib/i18n";
import { encodeQr, qrToSvgPath } from "@/lib/qr";
import { useProject } from "@/lib/project";

export type DetectedProvider =
  | { kind: "resend" | "sendgrid" | "mailgun" | "brevo"; apiKey: string }
  | { kind: "smtp"; host: string; port: string; username: string; password: string; security: "tls" | "starttls" | "none" };

/** Auto-detects mail provider type and credentials from a single pasted API key or smtp:// URI. */
export function detectProviderFromSecret(raw: string): DetectedProvider | null {
  const s = raw.trim();
  if (!s) return null;
  if (s.startsWith("smtp://") || s.startsWith("smtps://")) {
    try {
      const u = new URL(s);
      const isTLS = u.protocol === "smtps:";
      const defaultPort = isTLS ? "465" : "587";
      return {
        kind: "smtp",
        host: u.hostname,
        port: u.port || defaultPort,
        username: decodeURIComponent(u.username),
        password: decodeURIComponent(u.password),
        security: isTLS ? "tls" : u.port === "25" ? "none" : "starttls",
      };
    } catch {
      return null;
    }
  }
  if (s.startsWith("re_")) return { kind: "resend", apiKey: s };
  if (s.startsWith("SG.")) return { kind: "sendgrid", apiKey: s };
  if (s.startsWith("key-")) return { kind: "mailgun", apiKey: s };
  if (s.startsWith("xkeysib-")) return { kind: "brevo", apiKey: s };
  return null;
}

export function parseFirebaseServiceAccount(jsonText: string): { projectId: string; clientEmail: string; privateKey: string } | null {
  try {
    const parsed: unknown = JSON.parse(jsonText);
    if (!parsed || typeof parsed !== "object") return null;
    const obj = new Map<string, unknown>(Object.entries(parsed));
    const projectId = typeof obj.get("project_id") === "string" ? String(obj.get("project_id")) : "";
    const clientEmail = typeof obj.get("client_email") === "string" ? String(obj.get("client_email")) : "";
    const privateKey = typeof obj.get("private_key") === "string" ? String(obj.get("private_key")) : "";
    if (!projectId || !clientEmail || !privateKey) return null;
    return { projectId, clientEmail, privateKey };
  } catch {
    return null;
  }
}

export function parseAppleP8File(filename: string, content: string): { keyId: string; privateKey: string } | null {
  const keyMatch = /AuthKey_([A-Z0-9]{10})\.p8$/i.exec(filename);
  const trimmed = content.trim();
  if (!trimmed.includes("BEGIN PRIVATE KEY")) return null;
  return { keyId: keyMatch?.[1]?.toUpperCase() ?? "", privateKey: trimmed };
}

export function SmartProviderPaste({ onDetected }: { onDetected: (d: DetectedProvider) => void }) {
  useLocale();
  const [val, setVal] = useState("");
  const detected = useMemo(() => detectProviderFromSecret(val), [val]);

  return (
    <div className="grid gap-1.5 rounded-lg border border-border bg-bg-sunken p-3" data-testid="smart-provider-paste">
      <div className="flex items-center gap-1.5 text-xs font-medium text-fg-muted">
        <Sparkles size={13} aria-hidden="true" />
        <span>{t("Quick paste: API key or smtp:// URI")}</span>
      </div>
      <div className="flex gap-2">
        <Input
          type="password"
          value={val}
          onChange={(e) => setVal(e.target.value)}
          placeholder="re_..., SG...., key-..., xkeysib-..., or smtp://user:pass@host:587"
          aria-label={t("Quick paste API key or SMTP URI")}
          data-testid="smart-provider-input"
        />
        <Button
          type="button"
          variant="secondary"
          disabled={!detected}
          onClick={() => {
            if (!detected) return;
            onDetected(detected);
            setVal("");
            toast.success(t("Detected {kind} configuration", { kind: detected.kind }));
          }}
          data-testid="smart-provider-apply"
        >
          {t("Apply")}
        </Button>
      </div>
      {detected && (
        <span className="text-xs text-fg-subtle">{t("Recognized provider: {kind}", { kind: detected.kind })}</span>
      )}
    </div>
  );
}

export function CloudflareDnsSyncButton({ domainId, domainName, onSynced }: { domainId: string; domainName: string; onSynced?: () => void }) {
  useLocale();
  const project = useProject();
  const [open, setOpen] = useState(false);
  const [apiToken, setApiToken] = useState("");
  const [zoneId, setZoneId] = useState("");
  const [busy, setBusy] = useState(false);

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (!apiToken.trim()) return;
    setBusy(true);
    try {
      const res = await unwrap(
        api.POST("/v1/domains/{id}/dns-sync/cloudflare", {
          params: { header: scoped(project), path: { id: domainId } },
          body: { api_token: apiToken.trim(), ...(zoneId.trim() ? { zone_id: zoneId.trim() } : {}) },
        }),
      );
      toast.success(t("Cloudflare DNS synced"), {
        description: t("{created} created, {updated} updated", { created: String(res.created), updated: String(res.updated) }),
      });
      setApiToken("");
      setOpen(false);
      onSynced?.();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("Cloudflare DNS sync failed."));
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <Button type="button" variant="secondary" size="sm" onClick={() => setOpen(true)} data-testid="cf-dns-sync-open">
        <CloudUpload size={14} /> {t("Sync to Cloudflare")}
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{t("Sync DNS to Cloudflare")}</DialogTitle>
            <DialogDescription>
              {t("Uses a one-shot Cloudflare API token with DNS Edit permission for {domain}. Herald never stores or logs this token.", { domain: domainName })}
            </DialogDescription>
          </DialogHeader>
          <form id="cf-dns-sync-form" onSubmit={(e) => void onSubmit(e)} className="grid gap-3">
            <div className="field">
              <Label htmlFor="cf-api-token">{t("Cloudflare API token")}</Label>
              <Input id="cf-api-token" type="password" required value={apiToken} onChange={(e) => setApiToken(e.target.value)} data-testid="cf-api-token" />
            </div>
            <div className="field">
              <Label htmlFor="cf-zone-id">{t("Zone ID (optional)")}</Label>
              <Input id="cf-zone-id" value={zoneId} onChange={(e) => setZoneId(e.target.value)} placeholder={t("Auto-detected from domain")} />
            </div>
          </form>
          <DialogFooter>
            <Button variant="secondary" onClick={() => setOpen(false)}>{t("Cancel")}</Button>
            <Button type="submit" form="cf-dns-sync-form" disabled={busy || !apiToken.trim()} data-testid="cf-dns-sync-submit">
              {busy ? t("Syncing...") : t("Sync DNS records")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}

export function AndroidPairingQr({ url, token, senderId }: { url: string; token: string; senderId?: string }) {
  useLocale();
  const svg = useMemo(() => {
    try {
      const payload = JSON.stringify({ url, token, ...(senderId ? { sender_id: senderId } : {}) });
      return qrToSvgPath(encodeQr(payload));
    } catch {
      return null;
    }
  }, [url, token, senderId]);

  if (!svg) return null;
  return (
    <div className="flex flex-col items-center gap-2 rounded-lg border border-border bg-white p-4 text-black" data-testid="android-pairing-qr">
      <svg viewBox={svg.viewBox} className="size-40" role="img" aria-label={t("Android SMS pairing QR code")}>
        <path d={svg.d} fill="#111111" />
      </svg>
      <span className="text-xs text-[#5c5c5c]">{t("Scan in the Herald SMS Agent app to pair instantly.")}</span>
    </div>
  );
}

export function CredentialFileDrop({
  accept,
  label,
  onFile,
  testId,
}: {
  accept: string;
  label: string;
  onFile: (name: string, content: string) => void;
  testId: string;
}) {
  return (
    <label className="flex cursor-pointer items-center justify-center gap-2 rounded-lg border border-dashed border-border-strong bg-bg-sunken px-3 py-2 text-xs text-fg-muted hover:bg-bg-hover">
      <Upload size={14} aria-hidden="true" />
      <span>{label}</span>
      <input
        type="file"
        accept={accept}
        className="sr-only"
        data-testid={testId}
        onChange={(e) => {
          const f = e.target.files?.[0];
          if (!f) return;
          void f.text().then((txt) => onFile(f.name, txt));
          e.target.value = "";
        }}
      />
    </label>
  );
}
