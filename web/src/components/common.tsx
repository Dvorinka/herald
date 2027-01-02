import { Terminal } from "lucide-react";
import { m } from "motion/react";
import { useEffect, useId, useRef, useState, type KeyboardEvent, type ReactNode, type RefObject } from "react";
import { toast } from "sonner";

import type { EventStreamState } from "@/api/queries/events";
import { ApiError } from "@/api/client";
import { QuietTrumpet } from "@/components/brand/marks";
export { PageHead } from "@/components/brand/banner";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { springLayout } from "@/lib/motion";
import { t, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";

/** Segmented control; the thumb moves between options (layoutId). */
export function Seg<T extends string>({ value, options, onChange, label, wrap = false }: { value: T; options: { value: T; label: ReactNode }[]; onChange: (v: T) => void; label: string; wrap?: boolean }) {
  const id = useId();
  return (
    <div className={`seg${wrap ? " seg-wrap" : ""}`} role="group" aria-label={label}>
      {options.map((o) => (
        <button key={o.value} type="button" aria-pressed={o.value === value} onClick={() => onChange(o.value)} className="relative">
          {o.value === value && <m.span layoutId={`seg-${id}`} className="seg-thumb" transition={springLayout} />}
          <span className="relative">{o.label}</span>
        </button>
      ))}
    </div>
  );
}

/** Underline tabs with arrow-key navigation; the underline moves (layoutId).
 *  Panels pair by convention: `idPrefix` names the tabs (`<prefix>-<value>`);
 *  the panel for the active value renders
 *  `<div role="tabpanel" id="<prefix>-panel-<value>" aria-labelledby="<prefix>-<value>">`. */
export function Tabs<T extends string>({ value, tabs, onChange, label, idPrefix }: { value: T; tabs: { value: T; label: ReactNode; count?: number }[]; onChange: (v: T) => void; label: string; idPrefix?: string }) {
  const autoId = useId().replace(/:/g, "");
  const id = idPrefix ?? autoId;
  const refs = useRef<(HTMLButtonElement | null)[]>([]);
  const selected = tabs.findIndex((tab) => tab.value === value);
  useEffect(() => {
    const active = refs.current[selected];
    const list = active?.parentElement;
    if (!active || !list || list.scrollWidth <= list.clientWidth) return;
    const rect = active.getBoundingClientRect();
    const bounds = list.getBoundingClientRect();
    if (rect.left < bounds.left) list.scrollLeft += rect.left - bounds.left;
    if (rect.right > bounds.right) list.scrollLeft += rect.right - bounds.right;
  }, [selected]);
  const onKey = (e: KeyboardEvent, i: number) => {
    const d = e.key === "ArrowRight" || e.key === "ArrowDown" ? 1 : e.key === "ArrowLeft" || e.key === "ArrowUp" ? -1 : 0;
    if (!d) return;
    e.preventDefault();
    const next = (i + d + tabs.length) % tabs.length;
    const tab = tabs[next];
    if (tab) onChange(tab.value);
    refs.current[next]?.focus();
  };
  return (
    <div className="tabs" role="tablist" aria-label={label}>
      {tabs.map((tab, i) => (
        <button
          key={tab.value}
          ref={(el) => {
            refs.current[i] = el;
          }}
          className="tab"
          role="tab"
          type="button"
          id={`${id}-${tab.value}`}
          aria-controls={`${id}-panel-${tab.value}`}
          aria-selected={tab.value === value}
          tabIndex={tab.value === value ? 0 : -1}
          onClick={() => onChange(tab.value)}
          onKeyDown={(e) => onKey(e, i)}
          data-testid={`tab-${tab.value}`}
        >
          {tab.label}
          {tab.count !== undefined && <span className="n">{tab.count}</span>}
          {tab.value === value && <m.span layoutId={`tab-${id}`} className="tab-line" transition={springLayout} />}
        </button>
      ))}
    </div>
  );
}

/** Empty state: the quiet trumpet, what will show up here, and the next action. */
export function Empty({ title, children, action }: { title: string; children: ReactNode; action?: ReactNode }) {
  return (
    <div className="empty" data-testid="empty">
      <div className="empty-copy">
        <h2>{title}</h2>
        <div className="empty-t">{children}</div>
        {action}
      </div>
      <QuietTrumpet />
    </div>
  );
}

/** What failed, the API error code, the request id, and Retry. Never "something went wrong". */
export function ErrorState({ error, retry }: { error: unknown; retry?: () => void }) {
  useLocale();
  const e = error instanceof ApiError ? error : null;
  return (
    <div className="notice t-gules" role="alert" data-testid="error">
      <div className="title">{e?.status === 404 ? t("Not found") : t("herald could not load this")}</div>
      <div className="text">
        {e ? e.message : error instanceof Error ? error.message : t("The request failed.")}
        {e && (
          <span className="mt-2 block font-mono text-xs text-fg-subtle">
            {e.code}
            {e.requestId ? t(" - request {id}", { id: e.requestId }) : ""}
          </span>
        )}
      </div>
      {retry && (
        <div className="actions">
          <Button variant="secondary" size="sm" onClick={retry}>{t("Retry")}</Button>
        </div>
      )}
    </div>
  );
}

export function Loading({ rows = 3 }: { rows?: number }) {
  useLocale();
  return (
    <div className="grid gap-3" aria-busy="true" aria-label={t("Loading")}>
      {Array.from({ length: rows }, (_, i) => (
        <Skeleton key={i} className="h-14 w-full rounded-md bg-bg-hover" />
      ))}
    </div>
  );
}

/** The SSE connection state for a live list (ui.md section 2.10): the list keeps working on its poll while the stream reconnects. */
export function LiveIndicator({ state, testId }: { state: EventStreamState; testId: string }) {
  useLocale();
  const label = state === "live" ? t("Live") : state === "connecting" ? t("Connecting…") : state === "reconnecting" ? t("Reconnecting…") : t("Paused");
  return (
    <span className="live ms-auto" role="status" data-testid={testId} data-state={state}>
      {label}
    </span>
  );
}

/** Copy as cURL: the API call behind what is on screen (ui.md section 2). */
export function CurlButton({ method = "GET", path, body }: { method?: string; path: string; body?: unknown }) {
  useLocale();
  const project = useProject();
  const [busy, setBusy] = useState(false);
  const cmd = [
    `curl -sS -X ${method} "$HERALD_URL${path}"`,
    `  -H "Authorization: Bearer $HERALD_API_KEY"`,
    `  -H "Herald-Project: ${project}"`,
    ...(body !== undefined ? [`  -H "Content-Type: application/json"`, `  -d '${JSON.stringify(body).replaceAll("'", "'\\''")}'`] : []),
  ].join(" \\\n");
  return (
    <Button
      type="button"
      variant="secondary"
      size="icon"
      className="hide-sm"
      aria-label={t("Copy as cURL")}
      title={t("Copy the API request behind this view")}
      disabled={busy}
      onClick={() => {
        setBusy(true);
        void navigator.clipboard
          .writeText(cmd)
          .then(() => toast.success(t("Copied as cURL"), { description: `${method} ${path}` }))
          .finally(() => setBusy(false));
      }}
    >
      <Terminal />
    </Button>
  );
}

/** `message (code)` for an ApiError, plain words otherwise. */
export function errorText(err: unknown): string {
  return err instanceof ApiError ? `${err.message} (${err.code})` : t("The request failed.");
}

/** Honest empty state for live-only views when Test traffic mode is selected. */
export function TestModeEmpty({ channel, onSwitchLive }: { channel: string; onSwitchLive: () => void }) {
  useLocale();
  return (
    <Empty
      title={t("Test mode has no {channel} data", { channel })}
      action={<Button variant="secondary" onClick={onSwitchLive} data-testid="switch-to-live">{t("Switch to Live mode")}</Button>}
    >
      <p>{t("Herald keeps live and test traffic strictly separated. Switch back to Live mode to view real {channel} activity.", { channel })}</p>
    </Empty>
  );
}

/** J/K/Enter// for a list screen (ui.md section 1.5); returns the selected row index. */
export function useListKeys(count: number, onEnter: (index: number) => void, searchRef?: RefObject<HTMLInputElement | null>) {
  const [sel, setSel] = useState(0);
  useEffect(() => {
    const onKey = (e: globalThis.KeyboardEvent) => {
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      if (e.target instanceof HTMLElement && (e.target.isContentEditable || e.target.closest("input, textarea, select, [role='dialog'], [role='listbox'], [role='menu']"))) return;
      if (e.key === "/" && searchRef) {
        e.preventDefault();
        searchRef.current?.focus();
      } else if (e.key === "j") setSel((i) => Math.min(Math.max(0, count - 1), i + 1));
      else if (e.key === "k") setSel((i) => Math.max(0, i - 1));
      else if (e.key === "Enter" && count > 0 && !(e.target instanceof HTMLButtonElement || e.target instanceof HTMLAnchorElement)) {
        onEnter(Math.min(sel, count - 1));
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [count, sel, onEnter, searchRef]);
  return [sel, setSel] as const;
}
