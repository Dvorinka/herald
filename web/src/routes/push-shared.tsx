import { Select } from "@/components/ui/select";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { toast } from "sonner";

import { useMe } from "@/api/queries/auth";
import { ApiError } from "@/api/client";
import { Status } from "@/components/brand/marks";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { t, tText, useLocale } from "@/lib/i18n";
import { endpointHost, listPushMessages, listPushSenders, listPushSubscriptions, pushRoleAllows, senderKindLabel, createPushMessage, type PushMessage, type PushMessageStatus, type PushSender, type PushSubscription } from "@/lib/push";
import { useProject } from "@/lib/project";

export function usePushSubscriptions() {
  const project = useProject();
  return useQuery({ queryKey: ["push-subscriptions", project], queryFn: () => listPushSubscriptions(project), staleTime: 10_000 });
}

export function usePushSenders() {
  const project = useProject();
  return useQuery({ queryKey: ["push-senders", project], queryFn: () => listPushSenders(project), staleTime: 10_000 });
}

export function usePushMessages(filters: { status?: string; subscriptionId?: string }) {
  const project = useProject();
  return useQuery({
    queryKey: ["push-messages", project, filters.status ?? "", filters.subscriptionId ?? ""],
    queryFn: () => listPushMessages(project, { status: filters.status, subscription_id: filters.subscriptionId, limit: 50 }),
    staleTime: 5_000,
  });
}

export function useProjectRole(): string | undefined {
  const project = useProject();
  const me = useMe();
  return me.data?.projects.find((p) => p.slug === project)?.role;
}

export function canSendPush(role: string | undefined): boolean {
  return pushRoleAllows(role, "send");
}
export function canWritePush(role: string | undefined): boolean {
  return pushRoleAllows(role, "write");
}

export const PUSH_STATUSES: { value: PushMessageStatus; label: string }[] = [
  { value: "queued", label: "Queued" },
  { value: "sending", label: "Sending" },
  { value: "sent", label: "Sent" },
  { value: "failed", label: "Failed" },
  { value: "canceled", label: "Cancelled" },
];

export function PushStatusWord({ status }: { status: string }) {
  useLocale();
  const label = PUSH_STATUSES.find((s) => s.value === status)?.label ?? status;
  return <Status status={status === "canceled" ? "canceled" : status}>{tText(label)}</Status>;
}

export function subscriptionLabel(subs: PushSubscription[], id: string | null): string {
  if (!id) return "—";
  const found = subs.find((s) => s.id === id);
  return found ? endpointHost(found.endpoint) : id;
}

export function errorText(err: unknown): string {
  return err instanceof ApiError ? `${err.message} (${err.code})` : t("The request failed.");
}

/** Send a push: subscription picker, title, body, optional deep link. */
export function SendPushDialog({
  open,
  onOpenChange,
  subscriptions,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  subscriptions: PushSubscription[];
}) {
  useLocale();
  const project = useProject();
  const qc = useQueryClient();
  const senders = usePushSenders();
  const senderRows: PushSender[] = senders.data?.data ?? [];
  const active = subscriptions.filter((s) => s.status === "active");
  const [subscriptionId, setSubscriptionId] = useState("");
  const [title, setTitle] = useState("");
  const [body, setBody] = useState("");
  const [url, setUrl] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const reset = () => { setTitle(""); setBody(""); setUrl(""); setError(null); };
  const close = (next: boolean) => { onOpenChange(next); if (!next) reset(); };
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setBusy(true);
    try {
      const chosen = active.find((s) => s.id === subscriptionId) ?? active[0];
      const created = await createPushMessage(project, {
        subscriptionId: chosen?.id ?? "",
        senderId: chosen?.sender_id ?? undefined,
        title,
        body,
        url: url.trim() || undefined,
      });
      void qc.invalidateQueries({ queryKey: ["push-messages", project] });
      toast.success(t("Push queued"), { description: `${created.title} · ${created.status}` });
      close(false);
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="send-push-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Send push notification")}</DialogTitle>
          <DialogDescription>{t("herald delivers the notification to the chosen browser subscription through its push service.")}</DialogDescription>
        </DialogHeader>
        <form className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <div className="field">
            <Label htmlFor="push-subscription">{t("Subscription")}</Label>
            <Select
              id="push-subscription"
              className="h-9 rounded-md border border-border bg-bg px-3 text-sm"
              value={subscriptionId}
              onChange={(e) => setSubscriptionId(e.target.value)}
              data-testid="push-subscription-select"
            >
              <option value="">{active[0] ? `${endpointHost(active[0].endpoint)} · ${senderKindLabel(active[0], senderRows)}` : t("No active subscription")}</option>
              {active.map((s) => (
                <option key={s.id} value={s.id}>{endpointHost(s.endpoint)} · {senderKindLabel(s, senderRows)}{s.user_agent ? ` · ${s.user_agent.slice(0, 40)}` : ""}</option>
              ))}
            </Select>
            {active.length === 0 && (
              <p className="field-help">{t("No active push subscription yet. Enable notifications on a browser under Push → Subscriptions.")}</p>
            )}
          </div>
          <div className="field">
            <Label htmlFor="push-title">{t("Title")}</Label>
            <Input id="push-title" required value={title} onChange={(e) => setTitle(e.target.value)} maxLength={200} data-testid="push-title" />
          </div>
          <div className="field">
            <Label htmlFor="push-body">{t("Body")}</Label>
            <Textarea id="push-body" required value={body} onChange={(e) => setBody(e.target.value)} rows={3} data-testid="push-body" />
          </div>
          <div className="field">
            <Label htmlFor="push-url">{t("Link opened on click (optional)")}</Label>
            <Input id="push-url" value={url} onChange={(e) => setUrl(e.target.value)} placeholder="/inbox" data-testid="push-url" />
          </div>
          {error && <p className="text-sm text-gules-text" role="alert" data-testid="send-push-error">{error}</p>}
          <DialogFooter>
            <Button type="button" variant="secondary" onClick={() => close(false)}>{t("Cancel")}</Button>
            <Button type="submit" disabled={busy || active.length === 0} data-testid="send-push-submit">
              {busy ? t("Sending…") : t("Send push notification")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export type { PushMessage };
