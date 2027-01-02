import { Copy, Mail, MessageSquare, Phone, Plus, Search, ShieldCheck, X } from "lucide-react";
import { useMemo, useState, type FormEvent } from "react";
import { Link } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import { useCancelVerification, useCheckVerification, useCreateVerification, useVerifications } from "@/api/queries/verifications";
import { Pips } from "@/components/brand/devices";
import { Status } from "@/components/brand/marks";
import { Recent } from "@/components/brand/recent";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { NumberField } from "@/components/ui/number-field";
import { Label } from "@/components/ui/label";
import { formatRelative } from "@/lib/format";
import { t, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";
import { statusOf } from "@/lib/status";
import { routeForId } from "@/shell/nav";

type Verification = Schemas["Verification"];
type VerificationStatus = Schemas["VerificationStatus"];
type VerificationChannel = Schemas["VerificationChannel"];

const STATUS_OPTS = [
  { value: "all", label: "All" },
  { value: "pending", label: "Pending" },
  { value: "verified", label: "Verified" },
  { value: "failed", label: "Failed" },
  { value: "expired", label: "Expired" },
  { value: "canceled", label: "Canceled" },
] as const satisfies readonly { value: "all" | VerificationStatus; label: string }[];

const CHANNEL_OPTS = [
  { value: "all", label: "All" },
  { value: "email", label: "Email" },
  { value: "sms", label: "SMS" },
  { value: "voice", label: "Voice" },
] as const satisfies readonly { value: "all" | VerificationChannel; label: string }[];

const errText = (err: unknown) => (err instanceof ApiError ? `${err.message} (${err.code})` : t("The request failed."));

function SendVerificationDialog({
  open,
  onOpenChange,
  onCreated,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated: (v: Verification) => void;
}) {
  useLocale();
  const create = useCreateVerification();
  const [channel, setChannel] = useState<VerificationChannel>("email");
  const [to, setTo] = useState("");
  const [from, setFrom] = useState("");
  const [senderId, setSenderId] = useState("");
  const [brandName, setBrandName] = useState("Herald");
  const [codeLength, setCodeLength] = useState("6");
  const [ttlSeconds, setTtlSeconds] = useState("600");
  const [maxAttempts, setMaxAttempts] = useState("5");
  const [error, setError] = useState<string | null>(null);

  const reset = () => {
    setChannel("email");
    setTo("");
    setFrom("");
    setSenderId("");
    setBrandName("Herald");
    setCodeLength("6");
    setTtlSeconds("600");
    setMaxAttempts("5");
    setError(null);
  };

  const close = (next: boolean) => {
    onOpenChange(next);
    if (!next) reset();
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    const body: Schemas["CreateVerificationRequest"] = {
      channel,
      to: to.trim(),
      code_length: Number(codeLength) || 6,
      ttl_seconds: Number(ttlSeconds) || 600,
      max_attempts: Number(maxAttempts) || 5,
      ...(brandName.trim() ? { brand_name: brandName.trim() } : {}),
      ...(channel === "email" ? { from: from.trim() } : {}),
      ...(channel !== "email" && senderId.trim() ? { sender_id: senderId.trim() } : {}),
    };
    try {
      const created = await create.mutateAsync(body);
      toast.success(t("Verification sent"), { description: created.to });
      onCreated(created);
      close(false);
    } catch (err) {
      setError(errText(err));
    }
  };

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="send-verification-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Send verification code")}</DialogTitle>
          <DialogDescription>{t("Herald stores only a salted HMAC-SHA256 digest. Plaintext codes never appear in live API responses.")}</DialogDescription>
        </DialogHeader>
        <form id="send-verification-form" className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <div className="field">
            <Label>{t("Channel")}</Label>
            <Seg
              value={channel}
              label={t("Channel")}
              onChange={(v) => setChannel(v)}
              options={[
                { value: "email", label: t("Email") },
                { value: "sms", label: t("SMS") },
                { value: "voice", label: t("Voice") },
              ]}
            />
          </div>
          <div className="field">
            <Label htmlFor="ver-to">{channel === "email" ? t("Recipient email") : t("Phone number (E.164)")}</Label>
            <Input
              id="ver-to"
              required
              value={to}
              onChange={(e) => setTo(e.target.value)}
              placeholder={channel === "email" ? "alice@example.com" : "+14155550132"}
              data-testid="ver-to"
            />
          </div>
          {channel === "email" ? (
            <div className="field">
              <Label htmlFor="ver-from">{t("From address")}</Label>
              <Input
                id="ver-from"
                required
                value={from}
                onChange={(e) => setFrom(e.target.value)}
                placeholder="Auth <auth@mail.example.com>"
                data-testid="ver-from"
              />
            </div>
          ) : (
            <div className="field">
              <Label htmlFor="ver-sender">{t("Sender ID (optional)")}</Label>
              <Input
                id="ver-sender"
                value={senderId}
                onChange={(e) => setSenderId(e.target.value)}
                placeholder={channel === "sms" ? "smsnd_..." : "vcs_..."}
                data-testid="ver-sender"
              />
            </div>
          )}
          <div className="field">
            <Label htmlFor="ver-brand">{t("Brand name")}</Label>
            <Input id="ver-brand" value={brandName} onChange={(e) => setBrandName(e.target.value)} maxLength={80} />
          </div>
          <div className="grid grid-cols-3 gap-3">
            <div className="field">
              <Label htmlFor="ver-len">{t("Digits")}</Label>
              <NumberField id="ver-len" min={4} max={8} value={codeLength} onChange={(e) => setCodeLength(e.target.value)} />
            </div>
            <div className="field">
              <Label htmlFor="ver-ttl">{t("TTL (sec)")}</Label>
              <NumberField id="ver-ttl" min={60} max={3600} value={ttlSeconds} onChange={(e) => setTtlSeconds(e.target.value)} />
            </div>
            <div className="field">
              <Label htmlFor="ver-max">{t("Max attempts")}</Label>
              <NumberField id="ver-max" min={1} max={10} value={maxAttempts} onChange={(e) => setMaxAttempts(e.target.value)} />
            </div>
          </div>
          {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        </form>
        <DialogFooter>
          <Button variant="secondary" type="button" onClick={() => close(false)}>{t("Cancel")}</Button>
          <Button type="submit" form="send-verification-form" disabled={create.isPending} data-testid="ver-submit">
            {create.isPending ? t("Sending…") : t("Send code")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function CheckVerificationDialog({
  target,
  onOpenChange,
}: {
  target: Verification | null;
  onOpenChange: (open: boolean) => void;
}) {
  useLocale();
  const check = useCheckVerification();
  const [code, setCode] = useState("");
  const [result, setResult] = useState<Schemas["CheckVerificationResult"] | null>(null);
  const [error, setError] = useState<string | null>(null);

  const close = (next: boolean) => {
    onOpenChange(next);
    if (!next) {
      setCode("");
      setResult(null);
      setError(null);
    }
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!target) return;
    setError(null);
    try {
      const res = await check.mutateAsync({ id: target.id, code: code.trim() });
      setResult(res);
      if (res.valid) toast.success(t("Verification code matched"), { description: target.to });
    } catch (err) {
      setError(errText(err));
    }
  };

  return (
    <Dialog open={target !== null} onOpenChange={close}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="check-verification-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Verify code")}</DialogTitle>
          <DialogDescription>{target ? `${target.to} (${target.id})` : ""}</DialogDescription>
        </DialogHeader>
        <form id="check-verification-form" className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <div className="field">
            <Label htmlFor="ver-check-code">{t("Submitted code")}</Label>
            <Input
              id="ver-check-code"
              required
              autoComplete="one-time-code"
              className="mono num tracking-widest"
              value={code}
              onChange={(e) => setCode(e.target.value)}
              placeholder="123456"
              data-testid="ver-check-code"
            />
          </div>
          {result && (
            <div className={`rounded-md border px-3 py-2 text-sm ${result.valid ? "border-vert/40 text-vert-text" : "border-gules/40 text-gules-text"}`} data-testid="ver-check-result">
              <div className="font-medium">{result.valid ? t("Code accepted") : t("Code rejected")}</div>
              <div className="mt-1 text-xs num">
                {t("Status")}: {result.status} · {t("Attempts")}: {result.attempts}/{result.max_attempts} · {t("Remaining")}: {result.remaining_attempts}
              </div>
            </div>
          )}
          {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        </form>
        <DialogFooter>
          <Button variant="secondary" type="button" onClick={() => close(false)}>{t("Close")}</Button>
          <Button type="submit" form="check-verification-form" disabled={check.isPending} data-testid="ver-check-submit">
            {t("Check code")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export default function Verifications() {
  useLocale();
  const project = useProject();
  const [status, setStatus] = useState<"all" | VerificationStatus>("all");
  const [channel, setChannel] = useState<"all" | VerificationChannel>("all");
  const [toQuery, setToQuery] = useState("");
  const [sendOpen, setSendOpen] = useState(false);
  const [checking, setChecking] = useState<Verification | null>(null);
  const [lastTest, setLastTest] = useState<Verification | null>(null);

  const list = useVerifications({
    status: status === "all" ? undefined : status,
    channel: channel === "all" ? undefined : channel,
    to: toQuery.trim() || undefined,
  });
  const cancel = useCancelVerification();

  const rows = useMemo(() => list.data?.pages.flatMap((p) => p.data) ?? [], [list.data]);

  const onCancel = async (v: Verification) => {
    try {
      await cancel.mutateAsync(v.id);
      toast.success(t("Verification canceled"), { description: v.to });
    } catch (err) {
      toast.error(errText(err));
    }
  };

  return (
    <div className="grid gap-5">
      <PageHead
        title={t("Verifications")}
        sub={t("One-time codes sent over email, SMS, or voice. Stored as salted HMAC digests with rate caps and attempt lockouts.")}
        actions={
          <>
            <CurlButton method="POST" path="/v1/verifications" body={{ channel: "email", to: "alice@example.com", from: "auth@mail.example.com" }} />
            <Button onClick={() => setSendOpen(true)} data-testid="send-verification-btn">
              <Plus className="size-4" aria-hidden="true" />
              {t("Send verification")}
            </Button>
          </>
        }
      />

      <Recent label={t("Recent challenges")} items={rows.map((r) => ({ id: r.id, status: r.status, title: r.to }))} />

      {lastTest?.test_code && (
        <div className="card flex flex-wrap items-center justify-between gap-3 p-4" data-testid="ver-test-code-banner">
          <div className="grid gap-0.5 text-sm">
            <div className="font-medium">{t("Test-mode verification code")}</div>
            <div className="text-fg-muted">
              {lastTest.to} · <span className="mono num font-semibold text-fg">{lastTest.test_code}</span>
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button
              variant="secondary"
              size="sm"
              onClick={() => {
                void navigator.clipboard?.writeText(lastTest.test_code ?? "");
                toast.success(t("Copied test code"));
              }}
            >
              <Copy className="size-3.5" aria-hidden="true" />
              {t("Copy")}
            </Button>
            <Button size="sm" onClick={() => setChecking(lastTest)}>
              <ShieldCheck className="size-3.5" aria-hidden="true" />
              {t("Verify now")}
            </Button>
            <Button variant="ghost" size="sm" onClick={() => setLastTest(null)} aria-label={t("Dismiss")}>
              <X className="size-3.5" aria-hidden="true" />
            </Button>
          </div>
        </div>
      )}

      <div className="flex flex-wrap items-center gap-3">
        <Seg
          wrap
          value={status}
          label={t("Status filter")}
          onChange={setStatus}
          options={STATUS_OPTS.map((o) => ({ value: o.value, label: t(o.label) }))}
        />
        <Seg
          value={channel}
          label={t("Channel filter")}
          onChange={setChannel}
          options={CHANNEL_OPTS.map((o) => ({ value: o.value, label: t(o.label) }))}
        />
        <div className="relative min-w-52 flex-1 sm:max-w-xs">
          <Search className="pointer-events-none absolute start-3 top-1/2 size-4 -translate-y-1/2 text-fg-subtle" aria-hidden="true" />
          <Input
            className="ps-9"
            value={toQuery}
            onChange={(e) => setToQuery(e.target.value)}
            placeholder={t("Exact recipient")}
            aria-label={t("Filter by recipient")}
            data-testid="ver-filter-to"
          />
        </div>
      </div>

      {list.isLoading ? (
        <Loading rows={4} />
      ) : list.isError ? (
        <ErrorState error={list.error} retry={() => void list.refetch()} />
      ) : rows.length === 0 ? (
        <Empty
          title={t("No verification challenges yet")}
          action={
            <Button onClick={() => setSendOpen(true)}>
              <Plus className="size-4" aria-hidden="true" />
              {t("Send verification")}
            </Button>
          }
        >
          {t("Send a one-time code over email, SMS, or voice to inspect attempts, expiry, and linked message deliveries.")}
        </Empty>
      ) : (
        <div className="card card-flush overflow-x-auto">
          <table className="table table-stack sm-head" aria-label={t("Verifications")} data-testid="verifications-table">
            <colgroup>
              <col style={{ width: 120 }} />
              <col />
              <col style={{ width: 100 }} />
              <col style={{ width: 190 }} />
              <col style={{ width: 130 }} />
              <col style={{ width: 200 }} />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">{t("Status")}</th>
                <th scope="col">{t("Recipient")}</th>
                <th scope="col">{t("Attempts")}</th>
                <th scope="col">{t("Message")}</th>
                <th scope="col">{t("Expires")}</th>
                <th scope="col"><span className="sr-only">{t("Actions")}</span></th>
              </tr>
            </thead>
            <tbody>
              {rows.map((v) => {
                const msgPath = v.message_id ? routeForId(v.message_id) : null;
                return (
                  <tr key={v.id} data-testid={`ver-row-${v.id}`}>
                    <td><Status status={v.status} /></td>
                    <td>
                      <span className="who">
                        <span className="ch-dot" aria-hidden="true">{v.channel === "email" ? <Mail /> : v.channel === "sms" ? <MessageSquare /> : <Phone />}</span>
                        <span className="two">
                          <span>{v.to}</span>
                          <span className="s">{v.channel === "email" ? t("Email") : v.channel === "sms" ? t("SMS") : t("Voice")} · <span className="mono">{v.id}</span></span>
                        </span>
                      </span>
                    </td>
                    <td className="tabular" data-sm="hide"><Pips used={v.attempts} max={v.max_attempts} tincture={statusOf(v.status).tincture} /></td>
                    <td className="mono truncate text-xs" data-sm="hide">
                      {v.message_id ? (
                        msgPath ? (
                          <Link className="link" to={`/p/${project}/${msgPath}`}>{v.message_id}</Link>
                        ) : (
                          <span>{v.message_id}</span>
                        )
                      ) : (
                        <span className="text-fg-subtle">-</span>
                      )}
                    </td>
                    <td className="subtle" data-sm="when">
                      {v.verified_at ? formatRelative(v.verified_at) : formatRelative(v.expires_at)}
                    </td>
                    <td className="num" data-sm={v.status === "pending" ? "row" : "hide"}>
                      {v.status === "pending" ? (
                        <div className="inline-flex items-center gap-2">
                          <Button variant="secondary" size="sm" onClick={() => setChecking(v)} data-testid={`ver-check-btn-${v.id}`}>
                            {t("Verify code")}
                          </Button>
                          <Button variant="ghost" size="sm" disabled={cancel.isPending} onClick={() => void onCancel(v)} data-testid={`ver-cancel-btn-${v.id}`}>
                            {t("Cancel")}
                          </Button>
                        </div>
                      ) : (
                        <span className="text-xs text-fg-subtle">-</span>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      {list.hasNextPage && (
        <div className="flex justify-center">
          <Button variant="secondary" onClick={() => void list.fetchNextPage()} disabled={list.isFetchingNextPage}>
            {list.isFetchingNextPage ? t("Loading…") : t("Load more")}
          </Button>
        </div>
      )}

      <SendVerificationDialog
        open={sendOpen}
        onOpenChange={setSendOpen}
        onCreated={(v) => {
          if (v.test_code) setLastTest(v);
        }}
      />
      <CheckVerificationDialog target={checking} onOpenChange={(o) => !o && setChecking(null)} />
    </div>
  );
}
