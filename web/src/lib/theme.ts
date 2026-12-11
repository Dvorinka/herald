import { useCallback, useSyncExternalStore } from "react";

import { api } from "../api/client";

export type ThemePref = "light" | "dark" | "system";
export type Theme = "light" | "dark";

const KEY = "herald.theme";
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

/**
 * Loads the signed-in user's preferences once and applies the theme (and
 * returns the timezone for format.ts). Best-effort: logged-out visitors and
 * ?theme= screenshot runs keep today's local behaviour. Returns "" for the
 * timezone when nothing could be loaded or the user picked the browser zone.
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
    // Persist server-side best-effort; localStorage above already applied it,
    // and a signed-out tab simply has nowhere to save. The client middleware
    // also echoes the CSRF cookie; the generated type wants the header here.
    const csrf = /(?:^|;\s*)herald_csrf=([^;]*)/.exec(document.cookie)?.[1] ?? "";
    void api
      .PUT("/v1/me/preferences", {
        params: { header: { "X-Herald-CSRF": decodeURIComponent(csrf) } },
        body: { theme: pref },
      })
      .catch(() => undefined);
  }, []);
  const toggle = useCallback(() => setPref(resolved === "dark" ? "light" : "dark"), [resolved, setPref]);
  return { resolved, setPref, toggle };
}
