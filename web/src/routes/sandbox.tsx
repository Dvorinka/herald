import { ExternalLink, Trash2 } from "lucide-react";
import { useState } from "react";
import { useNavigate, useSearchParams } from "react-router";
import { toast } from "sonner";

import { ApiError } from "@/api/client";
import { useClearSandbox, useEmail, useEmails } from "@/api/queries";
import { Mark } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { addressOf, formatDateTime, formatRelative } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { useMode } from "@/lib/mode";
import { useNow } from "@/lib/now";
import { useProject } from "@/lib/project";
import { statusOf } from "@/lib/status";

import { Preview } from "./email";

/** Clear sandbox (ui.md section 3.18): confirmed hard delete of test-mode mail. */
function ClearSandbox() {
  useLocale();
  const [open, setOpen] = useState(false);
  const clear = useClearSandbox();
  const go = async () => {
    try {
      const res = await clear.mutateAsync();
      setOpen(false);
      toast.success(t("Sandbox cleared"), {
        description: tn(res.deleted, "{count} test-mode email deleted. Live email is untouched."),
      });
    } catch (err) {
      toast.error(t("Not cleared"), { description: err instanceof ApiError ? err.message : t("The request failed.") });
    }
  };
  return (
    <>
      <Button variant="secondary" onClick={() => setOpen(true)} data-testid="sandbox-clear">
        <Trash2 />
        {t("Clear sandbox")}
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="clear-sandbox">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">{t("Clear the sandbox?")}</DialogTitle>
            <DialogDescription>
              {t("herald deletes every test-mode email in this project, with their recipients and idempotency records. Live email is untouched, and the event log keeps its record of what was accepted.")}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
            <Button variant="secondary" onClick={() => setOpen(false)}>{t("Cancel")}</Button>
            <Button variant="danger" onClick={() => void go()} disabled={clear.isPending} data-testid="clear-sandbox-confirm">
              {clear.isPending ? t("Clearing") : t("Clear sandbox")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}

/** Sandbox inbox (ui.md sections 1.3, 3.18): what test-mode sends would have delivered. */
export default function Sandbox() {
  useLocale();
  const project = useProject();
  const navigate = useNavigate();
  const mode = useMode();
  const [, setParams] = useSearchParams();
  const list = useEmails({ mode: "test" });
  const rows = list.data?.pages.flatMap((p) => p.data) ?? [];
  const [picked, setPicked] = useState<string | null>(null);
  const selected = rows.find((r) => r.id === picked) ?? rows[0];
  const detail = useEmail(selected?.id ?? "");
  const now = useNow(60_000);
  const e = detail.data;
  const s = e ? statusOf(e.status) : null;

  // The inbox exists only in Test (ui.md section 3.18); a direct Live link says so.
  if (mode !== "test") {
    return (
      <>
        <PageHead title={t("Sandbox")} sub={t("Nothing here was delivered. Test-mode sends are accepted and recorded, but never handed to a provider.")} />
        <Empty title={t("Sandbox is a Test-mode view")} action={<Button onClick={() => setParams({ mode: "test" }, { replace: true })}>{t("Switch to Test")}</Button>}>
          {t("Test-mode mail is shown only while the Live/Test switch is on Test, under the hatched band, so it can never be mistaken for live mail.")}
        </Empty>
      </>
    );
  }

  return (
    <>
      <PageHead
        title={t("Sandbox")}
        sub={t("Nothing here was delivered. Test-mode sends are accepted and recorded, but never handed to a provider.")}
        actions={
          <>
            {rows.length > 0 && <ClearSandbox />}
            <CurlButton path="/v1/emails?mode=test" />
            {e && (
              <Button variant="secondary" onClick={() => void navigate(`/p/${project}/emails/${e.id}?mode=test`)} data-testid="sandbox-open">
                <ExternalLink />
                {t("Open as email")}
              </Button>
            )}
          </>
        }
      />
      {list.isError ? (
        <ErrorState error={list.error} retry={() => void list.refetch()} />
      ) : !list.data ? (
        <Loading rows={4} />
      ) : rows.length === 0 ? (
        <Empty title={t("Sandbox is empty")}>
          {t("Sends made with a test-mode key (")}<span className="mono">hk_test_…</span>{t(") land here instead of a provider: validated, suppression-checked and evented, delivered to no one. Mint one with ")}{" "}
          <span className="mono">POST /v1/api-keys</span> {t("and")} <span className="mono">"mode": "test"</span>.
        </Empty>
      ) : (
        <div className="grid items-start gap-8 lg:grid-cols-[340px_minmax(0,1fr)]">
          <div className="card overflow-hidden" style={{ padding: 0 }} data-testid="sandbox-list" aria-label={t("Test-mode emails")}>
            {rows.map((r) => (
              <button
                key={r.id}
                type="button"
                data-testid="sandbox-row"
                data-selected={selected?.id === r.id || undefined}
                aria-pressed={selected?.id === r.id}
                onClick={() => setPicked(r.id)}
                className={`block w-full border-b border-border px-4 py-3 text-left last:border-b-0 hover:bg-bg-hover ${selected?.id === r.id ? "bg-bg-hover" : ""}`}
              >
                <span className="block truncate text-sm font-medium">{r.subject}</span>
                <span className="mt-0.5 block truncate text-sm text-fg-muted">{r.to.join(", ")}</span>
                <span className="mt-1 block text-xs text-fg-subtle" title={formatDateTime(r.created_at)}>
                  <Mark status={r.status} label="" /> {formatRelative(r.created_at, now)}
                </span>
              </button>
            ))}
            {list.hasNextPage && (
              <div className="px-4 py-3">
                <button
                  type="button"
                  className="text-sm underline decoration-border-strong underline-offset-3"
                  onClick={() => void list.fetchNextPage()}
                  disabled={list.isFetchingNextPage}
                  data-testid="sandbox-more"
                >
                  {list.isFetchingNextPage ? t("Loading") : t("Load more")}
                </button>
              </div>
            )}
          </div>
          <div className="min-w-0" data-testid="sandbox-detail">
            {detail.isError ? (
              <ErrorState error={detail.error} retry={() => void detail.refetch()} />
            ) : !e || !s ? (
              <Loading rows={3} />
            ) : (
              <>
                <div className="mb-4 flex flex-wrap items-center gap-3">
                  <span className={`pill t-${s.tincture}`}>
                    <Mark status={e.status} label="" />
                    {s.label}
                  </span>
                  <span className="subtle text-sm">{e.last_event_at ? formatRelative(e.last_event_at) : formatRelative(e.created_at)}</span>
                </div>
                <h2 className="mb-2 text-xl font-semibold">{e.subject}</h2>
                <div className="head-meta mb-6">
                  <span>
                    {t("To")} <b>{e.to.join(", ")}</b>
                  </span>
                  <span>
                    {t("From")} <b>{addressOf(e.from)}</b>
                  </span>
                </div>
                <Preview e={e} />
                {(e.headers ?? []).length > 0 && (
                  <>
                    <h3 className="mb-2 mt-8 text-sm font-semibold">{t("Headers")}</h3>
                    <pre className="code" data-testid="sandbox-headers">
                      {(e.headers ?? []).map((h) => (
                        <span key={h.name + h.value} className="block">
                          <span className="k">{h.name}:</span> {h.value}
                        </span>
                      ))}
                    </pre>
                  </>
                )}
              </>
            )}
          </div>
        </div>
      )}
    </>
  );
}
