import { useSyncExternalStore } from "react";

import { api, csrfToken } from "../api/client";

import { en, type MessageKey, type PluralBaseKey } from "./messages";

export type Locale = "en" | "cs";

export const LOCALES: readonly Locale[] = ["en", "cs"];

const KEY = "herald.locale";

const isLocale = (v: string | null | undefined): v is Locale => v === "en" || v === "cs";

let csCatalogue: Record<string, string> | null = null;
let csLoadPromise: Promise<void> | null = null;

/** Lazily load the Czech catalogue chunk once when Czech is requested. */
export function ensureLocaleLoaded(locale: Locale = current): Promise<void> {
  if (locale !== "cs" || csCatalogue) return Promise.resolve();
  csLoadPromise ??= import("./messages-cs")
    .then((mod) => {
      csCatalogue = mod.cs;
      emit();
    })
    .catch((err) => {
      csLoadPromise = null;
      throw err;
    });
  return csLoadPromise;
}

/** BCP-47 tag for Intl: English keeps the en-US conventions the UI grew up with. */
export function intlLocale(locale: Locale = current): string {
  return locale === "cs" ? "cs-CZ" : "en-US";
}

function langParam(): Locale | null {
  try {
    const v = new URLSearchParams(location.search).get("lang");
    return isLocale(v) ? v : null;
  } catch {
    return null;
  }
}

function resolveInitial(): Locale {
  // ?lang=cs wins for screenshot/tool runs and is not persisted, mirroring
  // ?theme= in theme.ts.
  const forced = langParam();
  if (forced) return forced;
  try {
    const stored = localStorage.getItem(KEY);
    if (isLocale(stored)) return stored;
  } catch {
    // storage blocked: fall through to the browser language
  }
  try {
    if (navigator.language.toLowerCase().startsWith("cs")) return "cs";
  } catch {
    // no navigator (tests): English default
  }
  return "en";
}

let current: Locale = resolveInitial();
// Monotonic revision so useSyncExternalStore re-renders when the lazy Czech
// catalogue finishes loading even though the locale string itself is already
// "cs".
let revision = 0;

const listeners = new Set<() => void>();

function apply(): void {
  try {
    document.documentElement.lang = current;
  } catch {
    // no document (unit tests without jsdom): locale still applies in memory
  }
  listeners.forEach((l) => l());
}

apply();

function emit(): void {
  revision += 1;
  apply();
}

function subscribe(l: () => void) {
  listeners.add(l);
  return () => {
    listeners.delete(l);
  };
}

const getRevision = (): number => revision;
const getServerRevision = (): number => 0;

export function getLocale(): Locale {
  return current;
}

function storeLocal(locale: Locale): void {
  try {
    localStorage.setItem(KEY, locale);
  } catch {
    // storage blocked: the change still applies to this page in memory
  }
}

// Persist the choice server-side, best-effort, mirroring theme.ts: the
// signed-in user's /v1/me/preferences row wins over localStorage once
// hydrated, and a signed-out tab simply has nowhere to save.
function savePreference(locale: Locale): void {
  try {
    const csrf = csrfToken() ?? "";
    void api
      .PUT("/v1/me/preferences", {
        params: { header: { "X-Herald-CSRF": csrf } },
        body: { locale },
      })
      .catch(() => undefined);
  } catch {
    // no fetch/document (unit tests): localStorage is the record there
  }
}

/**
 * Sets the dashboard language for this page, persists it locally, and saves
 * it to the signed-in user's server preferences (best-effort).
 */
export function setLocale(next: Locale): void {
  current = next;
  storeLocal(next);
  if (next === "cs") void ensureLocaleLoaded("cs");
  emit();
  savePreference(next);
}

/**
 * Applies the server-stored locale (from /v1/me/preferences hydration in
 * theme.ts). Empty means the user never chose: keep the local resolution.
 * A ?lang= force wins over the server value, like ?theme= does. Does not
 * write back to the server.
 */
export function applyServerLocale(server: string | undefined): void {
  if (!server || !isLocale(server)) return;
  if (langParam()) return;
  current = server;
  storeLocal(server);
  if (server === "cs") void ensureLocaleLoaded("cs");
  emit();
}

type Params = Record<string, string | number>;

function interpolate(template: string, params: Params | undefined): string {
  if (!params) return template;
  return template.replace(/\{(\w+)\}/g, (whole, name: string) =>
    name in params ? String(params[name]) : whole,
  );
}

function lookup(locale: Locale, key: string): string | undefined {
  // SAFETY: keys reaching lookup are catalogue keys (typed t/tn call sites)
  // or runtime label values already used as catalogue keys; a miss is
  // handled by the en/key fallbacks in t/tn.
  const k = key as MessageKey;
  if (locale === "cs") return csCatalogue?.[k] ?? en[k];
  return en[k];
}

/** Translates a catalogue key in the current locale; `{name}` params interpolate. */
export function t(key: MessageKey, params?: Params): string {
  return interpolate(lookup(current, key) ?? key, params);
}

/**
 * Translates a catalogue string held in a plain data field (nav labels,
 * scope group names): the value itself is the English catalogue key.
 * Prefer the typed `t` for literals at call sites.
 */
export function tText(text: string, params?: Params): string {
  return interpolate(lookup(current, text) ?? text, params);
}

const pluralRules: Partial<Record<Locale, Intl.PluralRules>> = {};
function rulesFor(locale: Locale): Intl.PluralRules {
  return (pluralRules[locale] ??= new Intl.PluralRules(intlLocale(locale)));
}

/** CLDR plural category of `count` in `locale` ("one" | "few" | "other" here). */
export function pluralCategory(count: number, locale: Locale = current): string {
  return rulesFor(locale).select(count);
}

/**
 * Plural-aware translation: `tn(count, "{count} domain")` picks the
 * `#one` / `#few` / `#other` catalogue entry for the count's CLDR category
 * in the current locale (Czech: 1, 2–4, everything else). `{count}` is
 * filled with the locale-formatted number unless overridden in params.
 */
export function tn(count: number, key: PluralBaseKey, params?: Params): string {
  const category = pluralCategory(count);
  const candidates = [`${key}#${category}`, `${key}#other`, key] as const;
  for (const candidate of candidates) {
    const hit = lookup(current, candidate);
    if (hit !== undefined) {
      return interpolate(hit, { count: new Intl.NumberFormat(intlLocale()).format(count), ...params });
    }
  }
  return interpolate(key, { count: String(count), ...params });
}

/**
 * The translation hook for components: subscribes to locale changes so the
 * component re-renders in the new language. Non-component code (lib
 * helpers) uses the module-level `t` / `tn`, which read the same state.
 */
export function useTranslation() {
  useSyncExternalStore(subscribe, getRevision, getServerRevision);
  return { t, tn, tText, locale: current, setLocale };
}

/** Subscribes to locale changes without exposing the translators. */
export function useLocale(): Locale {
  useSyncExternalStore(subscribe, getRevision, getServerRevision);
  return current;
}
