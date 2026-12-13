import { useCallback, useSyncExternalStore } from "react";

import { api } from "../api/client";

export type Lang = "en" | "cs";
export const LANGS: readonly Lang[] = ["en", "cs"];

const KEY = "herald.language";

// English is the source dictionary; Czech covers the same keys. A missing
// key falls back to English, then to the key itself, so adding a string in
// one language never breaks the other. Screen-body copy migrates here
// screen by screen; strings not yet keyed stay English (see docs/api.md).
const en = {
  "nav.overview": "Overview",
  "nav.emails": "Emails",
  "nav.inbound": "Inbound",
  "nav.routes": "Routes",
  "nav.templates": "Templates",
  "nav.sandbox": "Sandbox",
  "nav.contacts": "Contacts",
  "nav.segments": "Segments & topics",
  "nav.broadcasts": "Broadcasts",
  "nav.triggers": "Triggers",
  "nav.analytics": "Analytics",
  "nav.domains": "Domains",
  "nav.providers": "Providers",
  "nav.suppressions": "Suppressions",
  "nav.api-keys": "API keys",
  "nav.webhooks": "Webhooks",
  "nav.events": "Event log",
  "nav.settings": "Settings",
  "nav.projects": "Projects",
  "nav.organizations": "Organizations",
  "group.mail": "Mail",
  "group.audience": "Audience",
  "group.deliverability": "Deliverability",
  "group.developers": "Developers",
  "group.instance": "Instance",
  "common.projects": "Projects",
  "common.noOrganization": "No organization",
  "common.searchOrJump": "Search or jump to",
  "common.signOut": "Sign out",
  "common.securitySettings": "Security settings",
  "common.language": "Language",
  "common.checkingWorkers": "Checking workers",
  "common.workersHealthy": "Workers healthy",
  "common.workersDegraded": "Workers degraded",
  "common.workersDown": "Workers down",
  "common.domain": "domain",
  "common.domains": "domains",
  "common.failed": "failed",
  "common.failing": "failing",
  "common.notVerified": "not verified",
  "common.setupStep": "setup step",
  "common.setupSteps": "setup steps",
  "common.left": "left",
  "palette.sendTestEmail": "Send test email",
  "palette.addDomain": "Add a sending domain",
  "palette.addWebhook": "Add a webhook endpoint",
  "palette.switchProject": "Switch project",
  "palette.toggleTheme": "Toggle theme",
  "palette.toggleMode": "Toggle Live/Test",
  "palette.themeHint": "theme",
  "palette.modeHint": "mode",
  "palette.switchToPrefix": "Switch to",
  "palette.noResults": "No results",
  "auth.signIn": "Sign in",
  "auth.createOwner": "Create the owner account",
  // status marks (status.ts labels keyed by status key)
  "status.queued": "Queued",
  "status.scheduled": "Scheduled",
  "status.sending": "Sending",
  "status.sent": "Sent",
  "status.delivered": "Delivered",
  "status.delayed": "Delayed",
  "status.bounced": "Bounced",
  "status.complained": "Complained",
  "status.failed": "Failed",
  "status.suppressed": "Suppressed",
  "status.canceled": "Canceled",
  "status.test": "Test",
  "status.received": "Received",
  "status.duplicate": "Duplicate",
  "status.parsed": "Parsed",
  "status.routed": "Routed",
  "status.verified": "Verified",
  "status.pending": "Pending",
  "status.found": "Found",
  "status.missing": "Missing",
  "status.mismatch": "Mismatch",
  "status.healthy": "Healthy",
  "status.degraded": "Degraded",
  "status.down": "Down",
  "status.enabled": "Enabled",
  "status.failing": "Failing",
  "status.disabled": "Disabled",
  "status.retrying": "Retrying",
  "status.ok": "Passed",
  "status.warn": "Warning",
  "status.pass": "Pass",
  "status.fail": "Fail",
  "status.softfail": "Soft fail",
  "status.draft": "Draft",
  "status.paused": "Paused",
  "status.completed": "Completed",
  "status.none": "None",
  "status.next": "Next",
};

const cs = {
  "nav.overview": "Přehled",
  "nav.emails": "E-maily",
  "nav.inbound": "Příchozí",
  "nav.routes": "Směrování",
  "nav.templates": "Šablony",
  "nav.sandbox": "Pískoviště",
  "nav.contacts": "Kontakty",
  "nav.segments": "Segmenty a témata",
  "nav.broadcasts": "Rozesílky",
  "nav.triggers": "Spouštěče",
  "nav.analytics": "Analytika",
  "nav.domains": "Domeny",
  "nav.providers": "Poskytovatelé",
  "nav.suppressions": "Blokace",
  "nav.api-keys": "API klíče",
  "nav.webhooks": "Webhooky",
  "nav.events": "Protokol událostí",
  "nav.settings": "Nastavení",
  "nav.projects": "Projekty",
  "nav.organizations": "Organizace",
  "group.mail": "Pošta",
  "group.audience": "Publikum",
  "group.deliverability": "Doručitelnost",
  "group.developers": "Vývojáři",
  "group.instance": "Instance",
  "common.projects": "Projekty",
  "common.noOrganization": "Bez organizace",
  "common.searchOrJump": "Hledat nebo skočit na",
  "common.signOut": "Odhlásit se",
  "common.securitySettings": "Nastavení zabezpečení",
  "common.language": "Jazyk",
  "common.checkingWorkers": "Kontrola workerů",
  "common.workersHealthy": "Workeři jsou zdraví",
  "common.workersDegraded": "Workeři jsou omezení",
  "common.workersDown": "Workeři jsou nedostupní",
  "common.domain": "doména",
  "common.domains": "domény",
  "common.failed": "neúspěšných",
  "common.failing": "selhávajících",
  "common.notVerified": "neověřených",
  "common.setupStep": "krok nastavení",
  "common.setupSteps": "kroků nastavení",
  "common.left": "zbývá",
  "palette.sendTestEmail": "Poslat testovací e-mail",
  "palette.addDomain": "Přidat odesílací doménu",
  "palette.addWebhook": "Přidat webhook endpoint",
  "palette.switchProject": "Přepnout projekt",
  "palette.toggleTheme": "Přepnout motiv",
  "palette.toggleMode": "Přepnout Live/Test",
  "palette.themeHint": "motiv",
  "palette.modeHint": "režim",
  "palette.switchToPrefix": "Přepnout na",
  "palette.noResults": "Žádné výsledky",
  "auth.signIn": "Přihlásit se",
  "auth.createOwner": "Vytvořit vlastnický účet",
  "status.queued": "Ve frontě",
  "status.scheduled": "Naplánováno",
  "status.sending": "Odesílání",
  "status.sent": "Odesláno",
  "status.delivered": "Doručeno",
  "status.delayed": "Zpožděno",
  "status.bounced": "Odmítnuto",
  "status.complained": "Stížnost",
  "status.failed": "Selhalo",
  "status.suppressed": "Blokováno",
  "status.canceled": "Zrušeno",
  "status.test": "Test",
  "status.received": "Přijato",
  "status.duplicate": "Duplikát",
  "status.parsed": "Zpracováno",
  "status.routed": "Směrováno",
  "status.verified": "Ověřeno",
  "status.pending": "Čeká",
  "status.found": "Nalezeno",
  "status.missing": "Chybí",
  "status.mismatch": "Neshoda",
  "status.healthy": "Zdravý",
  "status.degraded": "Omezený",
  "status.down": "Nedostupný",
  "status.enabled": "Zapnuto",
  "status.failing": "Selhává",
  "status.disabled": "Vypnuto",
  "status.retrying": "Opakování",
  "status.ok": "Prošlo",
  "status.warn": "Varování",
  "status.pass": "Prošlo",
  "status.fail": "Selhalo",
  "status.softfail": "Měkké selhání",
  "status.draft": "Koncept",
  "status.paused": "Pozastaveno",
  "status.completed": "Dokončeno",
  "status.none": "Žádné",
  "status.next": "Další",
};

type Dict = Record<string, string>;
const dicts: Record<Lang, Dict> = { en, cs };

let serverLang: Lang | null = null;
const listeners = new Set<() => void>();

function detect(): Lang {
  try {
    const v = localStorage.getItem(KEY);
    if (v === "en" || v === "cs") return v;
  } catch {
    // storage blocked: fall through to the browser language
  }
  return navigator.language.toLowerCase().startsWith("cs") ? "cs" : "en";
}

export function getLanguage(): Lang {
  return serverLang ?? detect();
}

/** BCP-47 tag for Intl formatters. */
export const intlLocale = (): string => (getLanguage() === "cs" ? "cs-CZ" : "en-US");

export function translate(key: string): string {
  const lang = getLanguage();
  return dicts[lang][key] ?? dicts.en[key] ?? key;
}

/** `t` short alias used at call sites. */
export const t = translate;

function emit() {
  document.documentElement.lang = getLanguage();
  listeners.forEach((l) => l());
}

function subscribe(l: () => void) {
  listeners.add(l);
  return () => listeners.delete(l);
}

const snapshot = (): Lang => getLanguage();

function storeLocal(lang: Lang) {
  try {
    localStorage.setItem(KEY, lang);
  } catch {
    // storage blocked: the change still applies this page via serverLang
  }
}

function savePreference(lang: Lang) {
  const csrf = /(?:^|;\s*)herald_csrf=([^;]*)/.exec(document.cookie)?.[1] ?? "";
  void api
    .PUT("/v1/me/preferences", {
      params: { header: { "X-Herald-CSRF": decodeURIComponent(csrf) } },
      body: { language: lang },
    })
    .catch(() => undefined);
}

/** Applies the server language when preferences hydrate (theme.ts). */
export function hydrateLanguage(lang: string): void {
  if (lang === "en" || lang === "cs") {
    serverLang = lang;
    storeLocal(lang);
    emit();
  }
}

export function useLanguage() {
  // SAFETY: the server snapshot is the constant "en", a valid Lang by construction.
  const lang = useSyncExternalStore(subscribe, snapshot, () => "en" as Lang);
  const setLang = useCallback((next: Lang) => {
    serverLang = next;
    storeLocal(next);
    emit();
    savePreference(next);
  }, []);
  const toggle = useCallback(() => setLang(getLanguage() === "cs" ? "en" : "cs"), [setLang]);
  return { lang, setLang, toggle, t: translate };
}
