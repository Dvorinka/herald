import { useState, type FormEvent } from "react";
import { Link, useNavigate } from "react-router";
import { toast } from "sonner";

import { ApiError } from "@/api/client";
import { useMe } from "@/api/queries/auth";
import { useDomains, useSenders } from "@/api/queries/domains";
import { useSendEmail } from "@/api/queries/emails";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { t, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";

/** Send test email: an ordinary POST /v1/emails, from a verified sending domain. */
export function SendTestDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (o: boolean) => void }) {
  useLocale();
  const project = useProject();
  const navigate = useNavigate();
  const me = useMe();
  const domains = useDomains();
  const senders = useSenders();
  const send = useSendEmail();
  const verified = domains.data?.data.filter((d) => d.sending && d.status === "verified") ?? [];
  const configuredSenders = senders.data?.data ?? [];
  const defaultSender = configuredSenders.find((s) => s.is_default) ?? configuredSenders[0];
  const [to, setTo] = useState("");
  const [from, setFrom] = useState("");
  const [error, setError] = useState<string | null>(null);
  const defaultFrom = defaultSender?.from_header ?? (verified[0] ? `herald@${verified[0].name}` : "");
  const defaultTo = me.data?.user.email ?? "";

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    try {
      const res = await send.mutateAsync({
        from: from || defaultFrom,
        to: [to || defaultTo],
        subject: t("Test from herald"),
        text: t("This is a test email sent from the herald dashboard."),
        tags: { kind: "test" },
      });
      onOpenChange(false);
      toast.success(t("Test email queued"), {
        description: res.id,
        action: { label: t("Open"), onClick: () => void navigate(`/p/${project}/emails/${res.id}`) },
      });
    } catch (err) {
      setError(err instanceof ApiError ? `${err.message} (${err.code})` : t("The request failed."));
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="send-test">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Send test email")}</DialogTitle>
          <DialogDescription>{t("Sends a real email through your provider, like any API call.")}</DialogDescription>
        </DialogHeader>
        {verified.length === 0 && domains.isSuccess ? (
          <p className="text-fg-muted">
            {t("herald can only send from a verified domain.")}{" "}
            <Link className="link" to={`/p/${project}/setup`} onClick={() => onOpenChange(false)}>
              {t("Add one")}
            </Link>
            .
          </p>
        ) : (
          <form className="grid gap-4" onSubmit={(e) => void submit(e)} id="send-test-form">
            <div className="field">
              <Label htmlFor="st-to">{t("To")}</Label>
              <Input id="st-to" type="email" required value={to || defaultTo} onChange={(e) => setTo(e.target.value)} />
            </div>
            <div className="field">
              <Label htmlFor="st-from">{t("From")}</Label>
              <Input id="st-from" required value={from || defaultFrom} onChange={(e) => setFrom(e.target.value)} />
              {configuredSenders.length > 0 && (
                <div className="mt-1 flex flex-wrap gap-1.5" role="group" aria-label={t("Saved sending addresses")}>
                  {configuredSenders.map((s) => (
                    <button key={s.id} type="button" className="chip" aria-pressed={(from || defaultFrom) === s.from_header} onClick={() => setFrom(s.from_header)}>
                      {s.email}
                    </button>
                  ))}
                </div>
              )}
            </div>
            {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
          </form>
        )}
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={() => onOpenChange(false)}>{t("Cancel")}</Button>
          <Button type="submit" form="send-test-form" disabled={send.isPending || verified.length === 0} data-testid="send-test-submit">
            {send.isPending ? t("Sending") : t("Send test email")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
