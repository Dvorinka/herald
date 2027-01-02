import { useCallback, useSyncExternalStore } from "react";

import { api } from "../api/client";

import { applyServerLocale } from "./i18n";

export type ThemePref = "light" | "dark" | "system";
export type Theme = "light" | "dark";
export type Density = "comfortable" | "compact";

export type SavedEmailFilter = {
  name: string;
  query: string;
};

export type UIPrefs = {
  overview_sections?: string[];
  pinned_nav?: string[];
  hidden_nav?: string[];
  accent?: string;
  default_range?: "24h" | "7d" | "30d" | "90d";
  saved_email_filters?: SavedEmailFilter[];
};

const KEY = "herald.theme";
const DENSITY_KEY = "herald.density";
const UI_PREFS_KEY = "herald.ui_prefs";
const media = () => window.matchMedia("(prefers-color-scheme: dark)");

// The server preference (GET /v1/me/preferences) wins over localStorage once
// hydrated; localStorage stays the pre-paint cache so first paint never
// flashes and tools that force ?theme= keep working (hydration skips then).
let serverPref: ThemePref | null = null;

function readPref(): ThemePref {
  if (serverPref !== null) return serverPref;
  try {
    const v = localStorage.getItem(KEY);
    if (v === "light" || v === "dark") return v;
  } catch {
    // storage blocked: fall through to the OS preference
  }
  return "system";
}

function resolve(pref: ThemePref): Theme {
  if (pref === "system") return media().matches ? "dark" : "light";
  return pref;
}

const listeners = new Set<() => void>();
function emit() {
  document.documentElement.setAttribute("data-theme", resolve(readPref()));
  listeners.forEach((l) => l());
}

function subscribe(l: () => void) {
  listeners.add(l);
  const m = media();
  m.addEventListener("change", emit);
  return () => {
    listeners.delete(l);
    m.removeEventListener("change", emit);
  };
}

// public/theme.js sets data-theme before first paint (and honours ?theme=);
// the attribute is the source of truth for what is on screen.
const snapshot = (): Theme =>
  document.documentElement.getAttribute("data-theme") === "dark" ? "dark" : "light";

function storeLocal(pref: ThemePref) {
  try {
    if (pref === "system") localStorage.removeItem(KEY);
    else localStorage.setItem(KEY, pref);
  } catch {
    // storage blocked: the change still applies to this page via the attribute
  }
}

// Density mirrors theme: the server value wins once hydrated, localStorage
// is only the pre-paint cache (public/theme.js sets data-density first).
let serverDensity: Density | null = null;

function readDensity(): Density {
  if (serverDensity !== null) return serverDensity;
  try {
    if (localStorage.getItem(DENSITY_KEY) === "compact") return "compact";
  } catch {
    // storage blocked: fall through to the comfortable default
  }
  return "comfortable";
}

const densityListeners = new Set<() => void>();
function emitDensity() {
  document.documentElement.setAttribute("data-density", readDensity());
  densityListeners.forEach((l) => l());
}

function subscribeDensity(l: () => void) {
  densityListeners.add(l);
  return () => {
    densityListeners.delete(l);
  };
}

const densitySnapshot = (): Density =>
  document.documentElement.getAttribute("data-density") === "compact" ? "compact" : "comfortable";

function storeDensityLocal(density: Density) {
  try {
    if (density === "comfortable") localStorage.removeItem(DENSITY_KEY);
    else localStorage.setItem(DENSITY_KEY, density);
  } catch {
    // storage blocked: the change still applies to this page via the attribute
  }
}

// Persist one preference field server-side, best-effort. The client
// middleware also echoes the CSRF cookie; the generated type wants the
// header here. A signed-out tab simply has nowhere to save.
let serverUIPrefs: UIPrefs | null = null;
const uiPrefsListeners = new Set<() => void>();

function readUIPrefs(): UIPrefs {
  if (serverUIPrefs !== null) return serverUIPrefs;
  try {
    const raw = localStorage.getItem(UI_PREFS_KEY);
    if (raw) {
      const parsed: unknown = JSON.parse(raw);
      if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
        // SAFETY: ui_prefs keys are validated by the server and callers read optional fields defensively.
        return parsed as UIPrefs;
      }
    }
  } catch {
    // storage blocked or malformed cache: use empty object
  }
  return {};
}

let uiPrefsCache: UIPrefs = readUIPrefs();

function storeUIPrefsLocal(next: UIPrefs) {
  uiPrefsCache = next;
  try {
    localStorage.setItem(UI_PREFS_KEY, JSON.stringify(next));
  } catch {
    // storage blocked
  }
}

function emitUIPrefs() {
  uiPrefsListeners.forEach((l) => l());
}

function subscribeUIPrefs(l: () => void) {
  uiPrefsListeners.add(l);
  return () => {
    uiPrefsListeners.delete(l);
  };
}

const EMPTY_UI_PREFS: UIPrefs = {};

function savePreference(
  body: { theme: ThemePref } | { density: Density } | { timezone: string } | { ui_prefs: UIPrefs },
) {
  const csrf = /(?:^|;\s*)herald_csrf=([^;]*)/.exec(document.cookie)?.[1] ?? "";
  void api
    .PUT("/v1/me/preferences", {
      params: { header: { "X-Herald-CSRF": decodeURIComponent(csrf) } },
      body,
    })
    .catch(() => undefined);
}

export function saveTimezone(timezone: string) {
  savePreference({ timezone });
}

export function updateUIPrefs(patch: Partial<UIPrefs>) {
  const next: UIPrefs = { ...readUIPrefs(), ...patch };
  serverUIPrefs = next;
  storeUIPrefsLocal(next);
  emitUIPrefs();
  savePreference({ ui_prefs: patch });
}

export function useUIPrefs() {
  const prefs = useSyncExternalStore(subscribeUIPrefs, () => uiPrefsCache, () => EMPTY_UI_PREFS);
  return { prefs, update: updateUIPrefs };
}

/**
 * Loads the signed-in user's preferences once and applies theme, density
 * and locale (and returns the timezone for format.ts). Best-effort:
 * logged-out visitors and ?theme= screenshot runs keep today's local
 * behaviour. Returns "" for the timezone when nothing could be loaded or
 * the user picked the browser zone.
 */
let hydrated = false;
export async function hydratePreferences(): Promise<string> {
  if (hydrated) return "";
  hydrated = true;
  if (new URLSearchParams(location.search).has("theme")) return "";
  try {
    const { data, error } = await api.GET("/v1/me/preferences");
    if (error || !data) return "";
    if (data.theme === "light" || data.theme === "dark" || data.theme === "system") {
      serverPref = data.theme;
      storeLocal(data.theme);
      emit();
    }
    if (data.density === "comfortable" || data.density === "compact") {
      serverDensity = data.density;
      storeDensityLocal(data.density);
      emitDensity();
    }
    if (data.ui_prefs && typeof data.ui_prefs === "object" && !Array.isArray(data.ui_prefs)) {
      // SAFETY: server validated ui_prefs allowlist and JSON object shape.
      const next = data.ui_prefs as UIPrefs;
      serverUIPrefs = next;
      storeUIPrefsLocal(next);
      emitUIPrefs();
    }
    // Locale follows the same server-wins rule (localStorage is only the
    // pre-paint cache; ?lang= forces and skips hydration here via apply).
    applyServerLocale(data.locale);
    return data.timezone ?? "";
  } catch {
    return "";
  }
}

export function useTheme() {
  const resolved = useSyncExternalStore(subscribe, snapshot, () => "light" as const);
  const setPref = useCallback((pref: ThemePref) => {
    serverPref = pref;
    storeLocal(pref);
    emit();
    savePreference({ theme: pref });
  }, []);
  const toggle = useCallback(() => setPref(resolved === "dark" ? "light" : "dark"), [resolved, setPref]);
  return { resolved, setPref, toggle };
}

export function useDensity() {
  const density = useSyncExternalStore(subscribeDensity, densitySnapshot, () => "comfortable" as const);
  const setDensity = useCallback((next: Density) => {
    serverDensity = next;
    storeDensityLocal(next);
    emitDensity();
    savePreference({ density: next });
  }, []);
  const toggle = useCallback(
    () => setDensity(density === "compact" ? "comfortable" : "compact"),
    [density, setDensity],
  );
  return { density, setDensity, toggle };
}
