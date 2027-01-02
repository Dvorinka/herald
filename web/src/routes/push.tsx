import { Select } from "@/components/ui/select";
import { Plus } from "lucide-react";
import { useState } from "react";
import { useNavigate, useSearchParams } from "react-router";

import { Recent } from "@/components/brand/recent";
import { CurlButton, Empty, ErrorState, Loading, PageHead, TestModeEmpty } from "@/components/common";
import { Button } from "@/components/ui/button";
import { formatRelative } from "@/lib/format";
import { t, tText, useLocale } from "@/lib/i18n";
import { endpointHost } from "@/lib/push";
import { useMode } from "@/lib/mode";
import { useProject } from "@/lib/project";
import { statusOf } from "@/lib/status";
import { PUSH_STATUSES, PushStatusWord, SendPushDialog, canSendPush, subscriptionLabel, useProjectRole, usePushMessages, usePushSubscriptions } from "./push-shared";

export default function PushMessages() {
  useLocale();
  const project = useProject();
  const mode = useMode();
  const navigate = useNavigate();
  const role = useProjectRole();
  const canSend = canSendPush(role);
  const [params, setParams] = useSearchParams();
  const status = params.get("status") ?? "";
  const subscriptionId = params.get("subscription_id") ?? "";
  const [sendOpen, setSendOpen] = useState(false);
  const subscriptions = usePushSubscriptions();
  const messages = usePushMessages({ status: status || undefined, subscriptionId: subscriptionId || undefined });
  const rows = messages.data?.data ?? [];
  const subRows = subscriptions.data?.data ?? [];

  const setFilter = (k: string, v: string) => {
    const next = new URLSearchParams(params);
    if (v) next.set(k, v);
    else next.delete(k);
    setParams(next, { replace: true });
  };

  if (mode === "test") {
    return (
      <div className="grid gap-5">
        <PageHead title={t("Push notifications")} sub={t("Web, FCM, and APNs notifications queued or sent to registered devices.")} />
        <TestModeEmpty channel={t("push")} onSwitchLive={() => void navigate(`/p/${project}/push`)} />
      </div>
    );
  }

  return (
    <div className="grid gap-5">
      <PageHead
        title={t("Push notifications")}
        sub={t("Web, FCM, and APNs notifications queued or sent to registered devices.")}
        actions={
          <>
            <CurlButton method="POST" path="/v1/push/messages" body={{ subscription_id: "pushsub_…", title: "Hello", body: "World" }} />
            <Button disabled={!canSend} onClick={() => setSendOpen(true)} data-testid="open-send-push">
              <Plus className="size-4" /> {t("Send push")}
            </Button>
          </>
        }
      />
      {!canSend && (
        <p className="text-sm text-fg-subtle" data-testid="push-send-scope-note">
          {t("Sending push notifications needs the push:send scope (or a non-viewer project role).")}
        </p>
      )}

      <Recent label={t("Recent messages")} items={rows.map((r) => ({ id: r.id, status: r.status, title: `${r.title}: ${statusOf(r.status).label}`, to: `/p/${project}/push/${r.id}` }))} />
      <div className="flex flex-wrap items-center gap-2">
        <div className="flex flex-wrap gap-1" role="group" aria-label={t("Status")}>
          <button type="button" className="chip" aria-pressed={status === ""} onClick={() => setFilter("status", "")} data-testid="push-facet-all">
            {t("All")}
          </button>
          {PUSH_STATUSES.map((s) => (
            <button key={s.value} type="button" className="chip" aria-pressed={status === s.value} onClick={() => setFilter("status", s.value)} data-testid={`push-facet-${s.value}`}>
              {tText(s.label)}
            </button>
          ))}
        </div>
        <Select
          className="h-9 rounded-md border border-border bg-bg px-3 text-sm"
          value={subscriptionId}
          onChange={(e) => setFilter("subscription_id", e.target.value)}
          aria-label={t("Subscription")}
          data-testid="push-subscription-filter"
        >
          <option value="">{t("All subscriptions")}</option>
          {subRows.map((s) => (
            <option key={s.id} value={s.id}>{endpointHost(s.endpoint)}</option>
          ))}
        </Select>
      </div>

      {messages.isError ? (
        <ErrorState error={messages.error} retry={() => void messages.refetch()} />
      ) : messages.isPending ? (
        <Loading rows={5} />
      ) : rows.length === 0 ? (
        <Empty
          title={t("No push notifications match")}
          action={canSend ? <Button onClick={() => setSendOpen(true)} data-testid="open-send-push-empty"><Plus className="size-4" /> {t("Send push")}</Button> : undefined}
        >
          {t("Notifications herald accepts appear here with their subscription, attempts and outcome.")}
        </Empty>
      ) : (
        <div className="card card-flush overflow-hidden">
          <table className="table table-stack" aria-label={t("Push notifications")} data-testid="push-messages-table">
            <thead>
              <tr>
                <th scope="col">{t("Status")}</th>
                <th scope="col">{t("Title")}</th>
                <th scope="col">{t("Subscription")}</th>
                <th scope="col" className="num">{t("Attempts")}</th>
                <th scope="col">{t("Created")}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((m) => (
                <tr
                  key={m.id}
                  data-testid="push-row"
                  tabIndex={0}
                  onClick={() => void navigate(`/p/${project}/push/${m.id}`)}
                  onKeyDown={(e) => { if (e.key === "Enter") void navigate(`/p/${project}/push/${m.id}`); }}
                >
                  <td><PushStatusWord status={m.status} /></td>
                  <td>
                    <span className="two">
                      <span>{m.title}</span>
                      {m.last_error && <span className="s">{m.last_error}</span>}
                    </span>
                  </td>
                  <td>{subscriptionLabel(subRows, m.subscription_id)}</td>
                  <td className="num">{m.attempts}</td>
                  <td title={m.created_at}>{formatRelative(m.created_at)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <SendPushDialog open={sendOpen} onOpenChange={setSendOpen} subscriptions={subRows} />
    </div>
  );
}
