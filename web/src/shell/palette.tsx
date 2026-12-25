import { Command } from "cmdk";
import { ArrowRight, CornerDownLeft, FlaskConical, Globe, Moon, Search, Send, Sun, Webhook } from "lucide-react";
import { useDeferredValue, useState } from "react";
import { useLocation, useNavigate } from "react-router";

import { useMe } from "@/api/queries/auth";
import { useDomains } from "@/api/queries/domains";
import { useEmailMatches } from "@/api/queries/emails";
import { useInboundMatches } from "@/api/queries/inbound";
import { useSuppressionMatches } from "@/api/queries/suppressions";
import { Blazon, Kbd, Mark } from "@/components/brand/marks";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { formatRelative } from "@/lib/format";
import { t, tText, useLocale } from "@/lib/i18n";
import { modeSuffix, useMode } from "@/lib/mode";
import { useProject } from "@/lib/project";
import { EMAIL_QUERY_KEYS, parseQuery, tokensToParams } from "@/lib/query-syntax";
import { useTheme } from "@/lib/theme";

import { ALL_NAV, routeForId } from "./nav";

/** Ctrl K: go to a screen, open an id, search mail and suppressions live, run an action. */
export function Palette({ open, onOpenChange, onSendTest }: { open: boolean; onOpenChange: (o: boolean) => void; onSendTest: () => void }) {
  useLocale();
  const project = useProject();
  const navigate = useNavigate();
  const location = useLocation();
  const me = useMe();
  const { toggle, resolved } = useTheme();
  const mode = useMode();
  const [q, setQ] = useState("");
  const go = (path: string) => {
    onOpenChange(false);
    setQ("");
    void navigate(path);
  };
  const toggleMode = () => {
    const search = new URLSearchParams(location.search);
    const toTest = mode !== "test";
    if (toTest) search.set("mode", "test");
    else search.delete("mode");
    const qs = search.toString();
    // The sandbox exists only in Test; leaving it for Live lands on Emails.
    if (!toTest && location.pathname.endsWith("/sandbox")) go(`/p/${project}/emails${qs ? `?${qs}` : ""}`);
    else go(`${location.pathname}${qs ? `?${qs}` : ""}`);
  };
  const idRoute = routeForId(q.trim());
  const term = useDeferredValue(q.trim());
  const lower = term.toLowerCase();
  const searching = term.length >= 2;

  // Live grouped search (ui.md 1.4): five per group, status marks first.
  // cmdk filtering is off; nav, actions and projects filter by hand below.
  const emailHits = useEmailMatches(searching ? term : "", mode);
  const inboundHits = useInboundMatches(searching ? term : "");
  const suppressionHits = useSuppressionMatches(searching ? term : "");
  const domains = useDomains();
  const emails = emailHits.data?.data ?? [];
  const inbound = inboundHits.data?.data ?? [];
  const suppressions = (suppressionHits.data?.data ?? []).slice(0, 5);
  const domainHits = searching
    ? (domains.data?.data ?? []).filter((d) => d.name.toLowerCase().includes(lower)).slice(0, 5)
    : [];
  const anyHits = emails.length + inbound.length + suppressions.length + domainHits.length > 0;
  const fetching = emailHits.isFetching || inboundHits.isFetching || suppressionHits.isFetching;

  const navHits = ALL_NAV.filter((n) => (n.key !== "sandbox" || mode === "test") && (!term || n.label.toLowerCase().includes(lower) || tText(n.label).toLowerCase().includes(lower)));
  const dark = resolved === "dark";
  const actionHits = [
    {
      value: "send test email",
      label: t("Send test email"),
      hint: "POST /v1/emails",
      icon: Send,
      run: () => {
        onOpenChange(false);
        onSendTest();
      },
    },
    {
      value: "add domain set up",
      label: t("Add a sending domain"),
      hint: "POST /v1/domains",
      icon: Globe,
      run: () => go(`/p/${project}/setup`),
    },
    {
      value: "add webhook endpoint",
      label: t("Add a webhook endpoint"),
      hint: "POST /v1/webhook-endpoints",
      icon: Webhook,
      run: () => go(`/p/${project}/webhooks?new=1`),
    },
    {
      value: "toggle live test mode sandbox",
      label: mode === "test" ? t("Switch to Live mode") : t("Switch to Test mode"),
      hint: mode === "test" ? t("Live traffic") : t("Sandbox traffic"),
      icon: FlaskConical,
      run: toggleMode,
    },
    {
      value: "toggle theme dark light",
      label: dark ? t("Switch to light theme") : t("Switch to dark theme"),
      hint: "",
      icon: dark ? Sun : Moon,
      run: () => {
        toggle();
        onOpenChange(false);
      },
    },
  ].filter((a) => !term || a.value.includes(lower) || a.label.toLowerCase().includes(lower));
  const projects = (me.data?.projects ?? []).filter((p) => !term || p.name.toLowerCase().includes(lower));

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent showCloseButton={false} className="palette top-[12vh] max-w-[min(680px,calc(100vw-32px))] translate-y-0 gap-0 rounded-[20px] p-0 sm:max-w-[680px]" data-testid="palette">
        <DialogTitle className="sr-only">{t("Search or jump to")}</DialogTitle>
        <Command label={t("Search or jump to")} loop shouldFilter={false}>
          <div className="palette-input">
            <Search size={20} className="text-fg-subtle" />
            <Command.Input value={q} onValueChange={setQ} placeholder={t("Search emails, open an id, or type a command")} className="h-full flex-1 bg-transparent text-[18px] outline-none placeholder:text-fg-subtle" />
          </div>
          <Command.List className="palette-body">
            {idRoute && (
              <Command.Group heading={t("Open")} className="palette-group-wrap">
                <Command.Item value={`open ${q.trim()}`} onSelect={() => go(`/p/${project}/${idRoute}${modeSuffix(mode)}`)} className="palette-item">
                  <ArrowRight size={18} /> <span className="mono">{q.trim()}</span><span className="s">{t("Open")}</span>
                </Command.Item>
              </Command.Group>
            )}
            {q.trim().length > 1 && !idRoute && (
              <Command.Group heading={t("Search")} className="palette-group-wrap">
                <Command.Item
                  value={`search emails ${q}`}
                  onSelect={() => {
                    // Same query syntax as the list filter: tokens become params, the rest is q.
                    const parsed = parseQuery(q.trim(), EMAIL_QUERY_KEYS);
                    const next = tokensToParams(parsed.tokens);
                    if (parsed.text) next.set("q", parsed.text);
                    if (mode === "test") next.set("mode", "test");
                    go(`/p/${project}/emails?${next.toString()}`);
                  }}
                  className="palette-item"
                >
                  <Search size={18} /> <span className="trunc">{t("Emails matching “{q}”", { q: q.trim() })}</span><span className="s">{t("Recipient, subject, tag")}</span>
                </Command.Item>
              </Command.Group>
            )}
            {emails.length > 0 && (
              <Command.Group heading={t("Emails")} className="palette-group-wrap">
                {emails.map((e) => (
                  <Command.Item key={e.id} value={`email ${e.id}`} onSelect={() => go(`/p/${project}/emails/${e.id}${modeSuffix(mode)}`)} className="palette-item" data-testid="palette-email">
                    <Mark status={e.status} /> <span className="trunc">{e.subject || t("(no subject)")}</span><span className="s">{e.to[0] ?? e.from} · {formatRelative(e.created_at)}</span>
                  </Command.Item>
                ))}
                <Command.Item value="show all emails" onSelect={() => go(`/p/${project}/emails?q=${encodeURIComponent(term)}${mode === "test" ? "&mode=test" : ""}`)} className="palette-item">
                  <Search size={18} /> <span className="trunc">{t("All emails matching “{term}”", { term })}</span><span className="s">{t("Show all")}</span>
                </Command.Item>
              </Command.Group>
            )}
            {inbound.length > 0 && (
              <Command.Group heading={t("Inbound")} className="palette-group-wrap">
                {inbound.map((m) => (
                  <Command.Item key={m.id} value={`inbound ${m.id}`} onSelect={() => go(`/p/${project}/inbound/${m.id}`)} className="palette-item" data-testid="palette-inbound">
                    <Mark status={m.status} /> <span className="trunc">{m.subject || t("(no subject)")}</span><span className="s">{m.from} · {formatRelative(m.received_at)}</span>
                  </Command.Item>
                ))}
                <Command.Item value="show all inbound" onSelect={() => go(`/p/${project}/inbound?q=${encodeURIComponent(term)}`)} className="palette-item">
                  <Search size={18} /> <span className="trunc">{t("All inbound matching “{term}”", { term })}</span><span className="s">{t("Show all")}</span>
                </Command.Item>
              </Command.Group>
            )}
            {suppressions.length > 0 && (
              <Command.Group heading={t("Suppressions")} className="palette-group-wrap">
                {suppressions.map((s) => (
                  <Command.Item key={s.id} value={`suppression ${s.id}`} onSelect={() => go(`/p/${project}/suppressions?q=${encodeURIComponent(s.address ?? s.domain ?? term)}`)} className="palette-item" data-testid="palette-suppression">
                    <Mark status="suppressed" /> <span className="trunc">{s.address ?? s.domain}</span><span className="s trunc" title={s.reason}>{s.type} · {s.reason}</span>
                  </Command.Item>
                ))}
              </Command.Group>
            )}
            {domainHits.length > 0 && (
              <Command.Group heading={t("Domains")} className="palette-group-wrap">
                {domainHits.map((d) => (
                  <Command.Item key={d.id} value={`domain ${d.name}`} onSelect={() => go(`/p/${project}/domains/${d.id}`)} className="palette-item" data-testid="palette-domain">
                    <Mark status={d.status} /> <span className="trunc">{d.name}</span><span className="s">{d.sending && d.receiving ? t("Sending and receiving") : d.receiving ? t("Receiving") : t("Sending")}</span>
                  </Command.Item>
                ))}
                <Command.Item value="show all domains" onSelect={() => go(`/p/${project}/domains?q=${encodeURIComponent(term)}`)} className="palette-item">
                  <Search size={18} /> <span className="trunc">{t("All domains matching “{term}”", { term })}</span><span className="s">{t("Show all")}</span>
                </Command.Item>
              </Command.Group>
            )}
            {searching && !anyHits && fetching && !idRoute && <div className="px-4 py-6 text-fg-muted">{t("Searching…")}</div>}
            {searching && !anyHits && !fetching && !idRoute && navHits.length === 0 && actionHits.length === 0 && (
              <div className="px-4 py-6 text-fg-muted">{t("Nothing matches “{term}”. Try an id like em_2xK9fQ7mRw4k, a provider message id, or a Message-ID.", { term })}</div>
            )}
            {navHits.length > 0 && (
              <Command.Group heading={t("Go to")} className="palette-group-wrap">
                {navHits.map((n) => (
                  <Command.Item key={n.key} value={`go ${n.label}`} onSelect={() => go(`/p/${project}/${n.path}${modeSuffix(mode)}`)} className="palette-item">
                    <n.icon size={18} strokeWidth={1.5} /> <span>{tText(n.label)}</span>
                    {n.hotkey && <span className="s"><Kbd>G</Kbd> <Kbd>{n.hotkey.toUpperCase()}</Kbd></span>}
                  </Command.Item>
                ))}
              </Command.Group>
            )}
            {actionHits.length > 0 && (
              <Command.Group heading={t("Actions")} className="palette-group-wrap">
                {actionHits.map((a) => (
                  <Command.Item key={a.value} value={a.value} onSelect={a.run} className="palette-item">
                    <a.icon size={18} strokeWidth={1.5} /> <span>{a.label}</span>{a.hint && <span className="s">{a.hint}</span>}
                  </Command.Item>
                ))}
              </Command.Group>
            )}
            {projects.length > 0 && (me.data?.projects.length ?? 0) > 1 && (
              <Command.Group heading={t("Projects")} className="palette-group-wrap">
                {projects.map((p) => (
                  <Command.Item key={p.slug} value={`project ${p.name}`} onSelect={() => go(`/p/${p.slug}/overview`)} className="palette-item">
                    <Blazon name={p.name} /> <span>{p.name}</span><span className="s capitalize">{p.role}</span>
                  </Command.Item>
                ))}
              </Command.Group>
            )}
          </Command.List>
          <div className="palette-foot">
            <span><Kbd>↑</Kbd><Kbd>↓</Kbd> {t("to move")}</span>
            <span><Kbd><CornerDownLeft size={11} /></Kbd> {t("to open")}</span>
            <span><Kbd>Esc</Kbd> {t("to close")}</span>
          </div>
        </Command>
      </DialogContent>
    </Dialog>
  );
}
